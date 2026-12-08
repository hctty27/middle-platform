package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"
	"hitall.com/middle-platform/config-center/internal/model"
	"hitall.com/middle-platform/config-center/internal/service"
)

// databaseError 将已知的 MySQL 错误转换为可识别的业务错误。
func databaseError(err error) error {
	var mysqlErr *mysql.MySQLError
	if !errors.As(err, &mysqlErr) {
		return err
	}
	if mysqlErr.Number == 1062 {
		switch {
		case strings.Contains(mysqlErr.Message, "uq_config_node_sibling"),
			strings.Contains(mysqlErr.Message, "uq_channel_app_code"),
			strings.Contains(mysqlErr.Message, "for key 'code'"),
			strings.Contains(mysqlErr.Message, "for key `code`"):
			return fmt.Errorf("%w: %w", ErrConflict, ErrDuplicateCode)
		case strings.Contains(mysqlErr.Message, "uq_config_subscriber_signing_secret"):
			return fmt.Errorf("%w: %w", ErrConflict, ErrDuplicateSecret)
		default:
			return fmt.Errorf("%w: %w", ErrConflict, ErrDuplicateValue)
		}
	}
	if mysqlErr.Number == 3819 || mysqlErr.Number == 1451 || mysqlErr.Number == 1452 {
		return fmt.Errorf("%w: 违反数据库约束", ErrConflict)
	}
	return err
}

// recordChange 在同一事务内递增版本并记录节点事件。
func recordChange(ctx context.Context, tx *sql.Tx, nodeID int64, operation string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE config_revision SET revision = revision + 1 WHERE id=1"); err != nil {
		return err
	}
	current, err := revision(ctx, tx)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO config_node_change_log(revision,node_id,operation,created_at) VALUES(?,?,?,UTC_TIMESTAMP())", current.Revision, nodeID, operation)
	return err
}

// lockRevision 锁定全局版本行，避免并发写入版本乱序。
func lockRevision(ctx context.Context, tx *sql.Tx) error {
	var current int64
	return tx.QueryRowContext(ctx, "SELECT revision FROM config_revision WHERE id=1 FOR UPDATE").Scan(&current)
}

// Create 校验父子关系后原子写入节点及版本事件。
func (s *Store) Create(ctx context.Context, input CreateNodeRequest) (Node, error) {
	if err := service.ValidateCreate(input); err != nil {
		return Node{}, err
	}
	if err := model.ValidateBusinessConfig(input.NodeType, input.Config); err != nil {
		return Node{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Node{}, err
	}
	defer tx.Rollback()
	// 在节点变更前锁定全局版本行，保证多实例写入的版本顺序。
	if err := lockRevision(ctx, tx); err != nil {
		return Node{}, err
	}

	// 祖先 ID 在创建时从父节点推导，避免调用方伪造跨游戏、跨大区的层级关系。
	var gameID, regionID *int64
	if input.NodeType != "game" {
		parent, err := scanNode(tx.QueryRowContext(ctx, "SELECT "+nodeColumns+" FROM config_node WHERE id=?", input.ParentID))
		if errors.Is(err, sql.ErrNoRows) {
			return Node{}, ErrInvalid
		}
		if err != nil {
			return Node{}, err
		}
		switch input.NodeType {
		case "region":
			if parent.NodeType != "game" {
				return Node{}, ErrInvalid
			}
			gameID = &parent.ID
		case "server_group":
			if parent.NodeType != "region" {
				return Node{}, ErrInvalid
			}
			gameID, regionID = parent.GameID, &parent.ID
		}
	}
	marketType := input.MarketType
	if input.NodeType == "game" && marketType == nil {
		defaultMarket := "domestic"
		marketType = &defaultMarket
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO config_node(game_id,region_id,node_type,env_type,market_type,code,name,status,config,remark,created_at,updated_at)
        VALUES(?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(),UTC_TIMESTAMP())`,
		gameID, regionID, input.NodeType, input.EnvType, marketType, input.Code, input.Name, *input.Status, input.Config, input.Remark)
	if err != nil {
		return Node{}, databaseError(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Node{}, err
	}
	if err := recordChange(ctx, tx, id, "UPSERT"); err != nil {
		return Node{}, err
	}
	node, err := scanNode(tx.QueryRowContext(ctx, "SELECT "+nodeColumns+" FROM config_node WHERE id=?", id))
	if err != nil {
		return Node{}, err
	}
	if err := tx.Commit(); err != nil {
		return Node{}, err
	}
	return node, nil
}

// Update 仅在字段确实变化时更新数据库和全局版本。
func (s *Store) Update(ctx context.Context, id int64, input UpdateNodeRequest) (Node, error) {
	if id <= 0 {
		return Node{}, ErrInvalid
	}
	if err := service.ValidateNode(input.Name, input.Status, input.Config, input.Remark); err != nil {
		return Node{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Node{}, err
	}
	defer tx.Rollback()
	if err := lockRevision(ctx, tx); err != nil {
		return Node{}, err
	}
	current, err := scanNode(tx.QueryRowContext(ctx, "SELECT "+nodeColumns+" FROM config_node WHERE id=?", id))
	if err != nil {
		return Node{}, err
	}
	if err := model.ValidateBusinessConfig(current.NodeType, input.Config); err != nil {
		return Node{}, err
	}
	if err := service.ValidateEnvType(current.NodeType, input.EnvType); err != nil {
		return Node{}, err
	}
	if err := service.ValidateMarketType(current.NodeType, input.MarketType); err != nil {
		return Node{}, err
	}
	marketType := input.MarketType
	if current.NodeType == "game" && marketType == nil {
		marketType = current.MarketType
		if marketType == nil {
			defaultMarket := "domestic"
			marketType = &defaultMarket
		}
	}
	if current.NodeType == "region" && (current.EnvType == nil || *current.EnvType != *input.EnvType) {
		// 只阻止目标环境不再支持的既有绑定。
		var incompatible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM config_node sg JOIN sdk_channel_app a
			ON (
				(sg.id = a.prod_server_group_id AND ? <> 'prod')
				OR (sg.id = a.test_server_group_id AND ? <> 'test')
			)
			WHERE sg.node_type='server_group' AND sg.region_id=?
		)`, *input.EnvType, *input.EnvType, id).Scan(&incompatible); err != nil {
			return Node{}, err
		}
		if incompatible {
			return Node{}, fmt.Errorf("%w: %w", ErrConflict, ErrRegionEnvInUse)
		}
	}
	code := current.Code
	codeChanged := input.Code != nil && *input.Code != current.Code
	if codeChanged {
		code = *input.Code
		if strings.TrimSpace(code) == "" || len([]rune(code)) > 128 {
			return Node{}, ErrInvalid
		}
		if err := validateNodeCodeChange(ctx, tx, current); err != nil {
			return Node{}, err
		}
	}
	moving := false
	if input.ParentID != nil {
		if current.NodeType != "region" || *input.ParentID <= 0 {
			return Node{}, ErrInvalid
		}
		moving = *input.ParentID != current.Parent()
		if moving {
			if err := moveRegion(ctx, tx, id, *input.ParentID, code); err != nil {
				return Node{}, err
			}
		}
	}
	// 只有数据确实变化时才递增全局 revision，避免无意义的回调广播。
	var unchanged sql.NullBool
	if err := tx.QueryRowContext(ctx, `SELECT (name <=> ?) AND (status <=> ?) AND (remark <=> ?)
		AND (config = CAST(? AS JSON)) AND (env_type <=> ?) AND (market_type <=> ?) FROM config_node WHERE id=?`,
		input.Name, *input.Status, input.Remark, input.Config, input.EnvType, marketType, id).Scan(&unchanged); err != nil {
		return Node{}, err
	}
	if moving || codeChanged || !unchanged.Valid || !unchanged.Bool {
		_, err := tx.ExecContext(ctx, `UPDATE config_node SET name=?,status=?,config=?,remark=?,env_type=?,market_type=?,code=?,updated_at=UTC_TIMESTAMP() WHERE id=?`,
			input.Name, *input.Status, input.Config, input.Remark, input.EnvType, marketType, code, id)
		if err != nil {
			return Node{}, databaseError(err)
		}
		if err := recordChange(ctx, tx, id, "UPSERT"); err != nil {
			return Node{}, err
		}
		current, err = scanNode(tx.QueryRowContext(ctx, "SELECT "+nodeColumns+" FROM config_node WHERE id=?", id))
		if err != nil {
			return Node{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Node{}, err
	}
	return current, nil
}

// validateNodeCodeChange 在全局版本锁内检查所有关联，不按渠道包状态过滤。
func validateNodeCodeChange(ctx context.Context, tx *sql.Tx, node Node) error {
	var query string
	var args []any
	switch node.NodeType {
	case "game":
		query = "SELECT code FROM sdk_channel_app WHERE game_id=? ORDER BY code LIMIT 20"
		args = []any{node.ID}
	case "region":
		query = `SELECT DISTINCT a.code FROM sdk_channel_app a
			JOIN config_node sg ON (sg.id=a.prod_server_group_id OR sg.id=a.test_server_group_id)
			WHERE sg.node_type='server_group' AND sg.region_id=? ORDER BY a.code LIMIT 20`
		args = []any{node.ID}
	case "server_group":
		query = "SELECT code FROM sdk_channel_app WHERE prod_server_group_id=? OR test_server_group_id=? ORDER BY code LIMIT 20"
		args = []any{node.ID, node.ID}
	default:
		return ErrInvalid
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return err
		}
		codes = append(codes, code)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(codes) > 0 {
		return fmt.Errorf("%w: %w；关联渠道包（最多显示20个）：%s", ErrConflict, ErrNodeCodeInUse, strings.Join(codes, "、"))
	}
	return nil
}

// moveRegion 在全局版本锁保护下迁移大区及区服组，拒绝所有现有渠道绑定。
func moveRegion(ctx context.Context, tx *sql.Tx, regionID, gameID int64, code string) error {
	var kind string
	err := tx.QueryRowContext(ctx, "SELECT node_type FROM config_node WHERE id=?", gameID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	if kind != "game" {
		return ErrInvalid
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT a.code FROM sdk_channel_app a
		JOIN config_node sg ON (sg.id=a.prod_server_group_id OR sg.id=a.test_server_group_id)
		WHERE sg.node_type='server_group' AND sg.region_id=? ORDER BY a.code LIMIT 20`, regionID)
	if err != nil {
		return err
	}
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			rows.Close()
			return err
		}
		codes = append(codes, code)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(codes) > 0 {
		return fmt.Errorf("%w: %w；绑定渠道包（最多显示20个）：%s", ErrConflict, ErrRegionGameInUse, strings.Join(codes, "、"))
	}
	if _, err := tx.ExecContext(ctx, "UPDATE config_node SET game_id=?,code=?,updated_at=UTC_TIMESTAMP() WHERE id=?", gameID, code, regionID); err != nil {
		return databaseError(err)
	}
	rows, err = tx.QueryContext(ctx, "SELECT id FROM config_node WHERE node_type='server_group' AND region_id=? ORDER BY id", regionID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE config_node SET game_id=?,updated_at=UTC_TIMESTAMP() WHERE node_type='server_group' AND region_id=?", gameID, regionID); err != nil {
		return databaseError(err)
	}
	for _, id := range ids {
		if err := recordChange(ctx, tx, id, "UPSERT"); err != nil {
			return err
		}
	}
	return nil
}

// Delete 拒绝删除仍有子节点的配置并记录删除事件。
func (s *Store) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockRevision(ctx, tx); err != nil {
		return err
	}
	current, err := scanNode(tx.QueryRowContext(ctx, "SELECT "+nodeColumns+" FROM config_node WHERE id=?", id))
	if err != nil {
		return err
	}
	// 按直接祖先字段判断是否存在子节点，拒绝产生孤儿配置。
	var childCondition string
	switch current.NodeType {
	case "game":
		childCondition = "node_type='region' AND game_id=?"
	case "region":
		childCondition = "node_type='server_group' AND region_id=?"
	case "server_group":
		childCondition = "1=0"
	default:
		return ErrInvalid
	}
	var count int64
	if current.NodeType != "server_group" {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM config_node WHERE "+childCondition, id).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			if current.NodeType == "game" {
				return fmt.Errorf("%w: %w", ErrConflict, ErrGameHasRegions)
			}
			return fmt.Errorf("%w: %w", ErrConflict, ErrRegionHasServerGroups)
		}
	}
	// 不能删除仍有渠道应用的游戏或仍有绑定的区服组。
	if current.NodeType == "game" {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sdk_channel_app WHERE game_id=?", id).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: %w", ErrConflict, ErrGameHasChannelApps)
		}
	}
	if current.NodeType == "server_group" {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sdk_channel_app WHERE prod_server_group_id=? OR test_server_group_id=?", id, id).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: %w", ErrConflict, ErrServerGroupInUse)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM config_node WHERE id=?", id); err != nil {
		return databaseError(err)
	}
	if err := recordChange(ctx, tx, id, "DELETE"); err != nil {
		return err
	}
	return tx.Commit()
}
