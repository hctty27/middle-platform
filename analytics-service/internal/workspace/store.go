// Package workspace 提供钉选看板卡片与 AI 对话历史的 MySQL 持久化存储。
// 若尚未在独立库 ops_analytics 执行 db/full/ops_analytics.sql，所有读写统一返回 ErrWorkspaceNotInitialized，绝不阻塞核心看板。
package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

var (
	ErrWorkspaceNotInitialized = errors.New("工作区数据表尚未初始化，请先在独立库 ops_analytics 执行 db/full/ops_analytics.sql")
	ErrNotFound                = errors.New("记录不存在")
)

type PinnedChartSpec struct {
	ChartType string   `json:"chart_type"`
	Title     string   `json:"title"`
	XField    string   `json:"x_field"`
	YFields   []string `json:"y_fields"`
	YLabels   []string `json:"y_labels"`
}

type PinnedQueryPayload struct {
	SQL    string           `json:"sql,omitempty"`
	Params map[string]any   `json:"params,omitempty"`
	Chart  *PinnedChartSpec `json:"chart,omitempty"`
}

type PinnedCard struct {
	ID           uint64             `json:"id"`
	OwnerSubject string             `json:"owner_subject"`
	GameID       int64              `json:"game_id"`
	Title        string             `json:"title"`
	Description  string             `json:"description"`
	SourceType   string             `json:"source_type"`
	ToolName     string             `json:"tool_name"`
	Payload      PinnedQueryPayload `json:"payload"`
	CreatedAt    time.Time          `json:"created_at"`
	UpdatedAt    time.Time          `json:"updated_at"`
}

type AISessionMeta struct {
	ID           string    `json:"id"`
	OwnerSubject string    `json:"owner_subject"`
	GameID       int64     `json:"game_id"`
	Title        string    `json:"title"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type AISession struct {
	ID           string          `json:"id"`
	OwnerSubject string          `json:"owner_subject"`
	GameID       int64           `json:"game_id"`
	Title        string          `json:"title"`
	ContextJSON  json.RawMessage `json:"context"`
	MessagesJSON json.RawMessage `json:"messages"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1146 {
		return ErrWorkspaceNotInitialized
	}
	return err
}

func (s *Store) ListPinned(ctx context.Context, owner string, gameID int64) ([]PinnedCard, error) {
	if s == nil || s.db == nil {
		return nil, ErrWorkspaceNotInitialized
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, owner_subject, game_id, title, description, source_type, tool_name, query_payload, created_at, updated_at
		FROM analytics_pinned_card
		WHERE owner_subject = ? AND game_id = ?
		ORDER BY id DESC LIMIT 100`, owner, gameID)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()

	out := make([]PinnedCard, 0, 16)
	for rows.Next() {
		var c PinnedCard
		var payloadStr string
		if err := rows.Scan(&c.ID, &c.OwnerSubject, &c.GameID, &c.Title, &c.Description, &c.SourceType, &c.ToolName, &payloadStr, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		if payloadStr != "" {
			_ = json.Unmarshal([]byte(payloadStr), &c.Payload)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreatePinned(ctx context.Context, card PinnedCard) (PinnedCard, error) {
	if s == nil || s.db == nil {
		return PinnedCard{}, ErrWorkspaceNotInitialized
	}
	raw, err := json.Marshal(card.Payload)
	if err != nil {
		return PinnedCard{}, fmt.Errorf("编码钉选配置失败: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_pinned_card (owner_subject, game_id, title, description, source_type, tool_name, query_payload)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		card.OwnerSubject, card.GameID, strings.TrimSpace(card.Title), strings.TrimSpace(card.Description),
		card.SourceType, card.ToolName, string(raw))
	if err != nil {
		return PinnedCard{}, mapDBError(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return PinnedCard{}, err
	}
	return s.GetPinned(ctx, card.OwnerSubject, card.GameID, uint64(id))
}

func (s *Store) GetPinned(ctx context.Context, owner string, gameID int64, id uint64) (PinnedCard, error) {
	if s == nil || s.db == nil {
		return PinnedCard{}, ErrWorkspaceNotInitialized
	}
	var c PinnedCard
	var payloadStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, owner_subject, game_id, title, description, source_type, tool_name, query_payload, created_at, updated_at
		FROM analytics_pinned_card
		WHERE id = ? AND owner_subject = ? AND game_id = ?`, id, owner, gameID).
		Scan(&c.ID, &c.OwnerSubject, &c.GameID, &c.Title, &c.Description, &c.SourceType, &c.ToolName, &payloadStr, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return PinnedCard{}, mapDBError(err)
	}
	if payloadStr != "" {
		_ = json.Unmarshal([]byte(payloadStr), &c.Payload)
	}
	return c, nil
}

func (s *Store) DeletePinned(ctx context.Context, owner string, gameID int64, id uint64) error {
	if s == nil || s.db == nil {
		return ErrWorkspaceNotInitialized
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM analytics_pinned_card WHERE id = ? AND owner_subject = ? AND game_id = ?`, id, owner, gameID)
	if err != nil {
		return mapDBError(err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListSessions(ctx context.Context, owner string, gameID int64) ([]AISessionMeta, error) {
	if s == nil || s.db == nil {
		return nil, ErrWorkspaceNotInitialized
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, owner_subject, game_id, title, updated_at
		FROM analytics_ai_session
		WHERE owner_subject = ? AND game_id = ?
		ORDER BY updated_at DESC LIMIT 50`, owner, gameID)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer rows.Close()

	out := make([]AISessionMeta, 0, 16)
	for rows.Next() {
		var m AISessionMeta
		if err := rows.Scan(&m.ID, &m.OwnerSubject, &m.GameID, &m.Title, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetSession(ctx context.Context, owner string, gameID int64, id string) (AISession, error) {
	if s == nil || s.db == nil {
		return AISession{}, ErrWorkspaceNotInitialized
	}
	var sess AISession
	var ctxStr, msgStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, owner_subject, game_id, title, context_json, messages_json, created_at, updated_at
		FROM analytics_ai_session
		WHERE id = ? AND owner_subject = ? AND game_id = ?`, id, owner, gameID).
		Scan(&sess.ID, &sess.OwnerSubject, &sess.GameID, &sess.Title, &ctxStr, &msgStr, &sess.CreatedAt, &sess.UpdatedAt)
	if err != nil {
		return AISession{}, mapDBError(err)
	}
	if ctxStr == "" {
		ctxStr = "{}"
	}
	if msgStr == "" {
		msgStr = "[]"
	}
	sess.ContextJSON = json.RawMessage(ctxStr)
	sess.MessagesJSON = json.RawMessage(msgStr)
	return sess, nil
}

func (s *Store) SaveSession(ctx context.Context, sess AISession) error {
	if s == nil || s.db == nil {
		return ErrWorkspaceNotInitialized
	}
	ctxStr := strings.TrimSpace(string(sess.ContextJSON))
	if ctxStr == "" {
		ctxStr = "{}"
	}
	msgStr := strings.TrimSpace(string(sess.MessagesJSON))
	if msgStr == "" {
		msgStr = "[]"
	}
	title := strings.TrimSpace(sess.Title)
	if len([]rune(title)) > 180 {
		title = string([]rune(title)[:180])
	}
	if title == "" {
		title = "新对话"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO analytics_ai_session (id, owner_subject, game_id, title, context_json, messages_json)
		VALUES (?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.OwnerSubject, sess.GameID, title, ctxStr, msgStr)
	var duplicate *mysql.MySQLError
	if !errors.As(err, &duplicate) || duplicate.Number != 1062 {
		return mapDBError(err)
	}
	const match = ` WHERE id = ? AND owner_subject = ? AND game_id = ?`
	res, err := s.db.ExecContext(ctx, `UPDATE analytics_ai_session SET title = ?, context_json = ?, messages_json = ?`+match,
		title, ctxStr, msgStr, sess.ID, sess.OwnerSubject, sess.GameID)
	if err != nil {
		return mapDBError(err)
	}
	n, err := res.RowsAffected()
	if err != nil || n > 0 {
		return err
	}
	// MySQL 对相同内容的重复保存也可能返回零变更行。
	var exists int
	return mapDBError(s.db.QueryRowContext(ctx, `SELECT 1 FROM analytics_ai_session`+match, sess.ID, sess.OwnerSubject, sess.GameID).Scan(&exists))
}

func (s *Store) DeleteSession(ctx context.Context, owner string, gameID int64, id string) error {
	if s == nil || s.db == nil {
		return ErrWorkspaceNotInitialized
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM analytics_ai_session WHERE id = ? AND owner_subject = ? AND game_id = ?`, id, owner, gameID)
	if err != nil {
		return mapDBError(err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}
