package eventarchive

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/logging"
)

type workerConfig struct {
	Storage string `yaml:"storage"`
	ClickHouseDSN string `yaml:"clickhouseDSN"`
	CutoverSequence uint64 `yaml:"cutoverSequence"`
	Manifest string `yaml:"manifest"`
	Enabled bool `yaml:"enabled"`
	HealthAddress string `yaml:"healthAddress"`
	DatabaseDSN string `yaml:"databaseDSN"`
	EventArchive settings.EventArchive `yaml:"eventArchive"`
	Log logging.Config `yaml:"log"`
}
const durable = "sdk-event-archive-writer"
const deadLetterStream = "SDK_EVENT_ARCHIVE_DLQ"
const deadLetterSubject = "sdk.event.archive.dlq"
const retryLimit = 10
const batchSize = 50

const defaultRetryDelay = 5 * time.Second

func RunWorker(ctx context.Context, path string) error {
	cfg, err := loadWorkerConfig(path)
	if err != nil { return err }
	if err := logging.Init("sdk-event-worker", cfg.Log); err != nil { return err }
	return runWorkerConfig(ctx, cfg, defaultRetryDelay)
}

func runWorker(ctx context.Context, path string, retryDelay time.Duration) error {
	cfg, err := loadWorkerConfig(path)
	if err != nil { return err }
	return runWorkerConfig(ctx, cfg, retryDelay)
}

func loadWorkerConfig(path string) (workerConfig,error) {
	cfg:=workerConfig{Storage:"mysql",Log:logging.Default(),HealthAddress:"127.0.0.1:8232", EventArchive:settings.EventArchive{
		Stream:"SDK_EVENT_ARCHIVE",Subject:"sdk.event.archive",MaxAge:"0s",MaxBytes:5*1024*1024*1024,
		MaxMessages:10_000_000,Replicas:1,ConnectTimeout:"2s",PublishTimeout:"500ms",
	}}
	cfg.Log.AccessEnabled=false
	if err:=bootstrap.ReadYAML(path,&cfg);err!=nil{return cfg,err}
	if err:=cfg.Log.ApplyEnv();err!=nil{return cfg,err}
	bootstrap.OverrideString("SDK_EVENT_ARCHIVE_URL",&cfg.EventArchive.URL)
	bootstrap.OverrideString("SDK_EVENT_WORKER_DSN",&cfg.DatabaseDSN)
	bootstrap.OverrideString("SDK_EVENT_WORKER_STORAGE",&cfg.Storage)
	bootstrap.OverrideString("SDK_EVENT_WORKER_CLICKHOUSE_DSN",&cfg.ClickHouseDSN)
	bootstrap.OverrideString("SDK_EVENT_WORKER_MANIFEST",&cfg.Manifest)
	if cfg.Storage!="mysql" && cfg.Storage!="clickhouse" {return cfg,errors.New("storage 必须为 mysql 或 clickhouse")}
	if cfg.Enabled {
		if cfg.Storage=="clickhouse" {
			if strings.TrimSpace(cfg.ClickHouseDSN)=="" {return cfg,errors.New("必须配置 clickhouseDSN 或 SDK_EVENT_WORKER_CLICKHOUSE_DSN")}
			if cfg.CutoverSequence>0 && strings.TrimSpace(cfg.DatabaseDSN)=="" {return cfg,errors.New("切换期必须配置冻结源库 databaseDSN 或 SDK_EVENT_WORKER_DSN")}
		}
		cfg.EventArchive.Enabled=true
		if err:=settings.ValidateArchiveConfig(cfg.EventArchive);err!=nil{return cfg,err}
	}
	return cfg,nil
}

func runWorkerConfig(ctx context.Context,cfg workerConfig,retryDelay time.Duration) error {
	if retryDelay <= 0 { retryDelay=defaultRetryDelay }
	slog.Info("事件归档 Worker 启动","enabled",cfg.Enabled,"health_address",cfg.HealthAddress,"stream",cfg.EventArchive.Stream,"subject",cfg.EventArchive.Subject)
	defer func(){ if ctx.Err()!=nil { slog.Info("事件归档 Worker 正常关闭") } }()
	ln,err:=net.Listen("tcp",cfg.HealthAddress)
	if err!=nil{return err}
	defer ln.Close()
	mux:=http.NewServeMux()
	mux.HandleFunc("/health/live",func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(200)})
	var ready atomic.Bool
	var db *sql.DB
	var writer *chWorker
	var p *Publisher
	if cfg.Enabled {
		start,cancel:=context.WithTimeout(ctx,15*time.Second)
		defer cancel()
		if cfg.Storage=="clickhouse" {
			writer,err=openCHWriter(start,cfg.ClickHouseDSN,cfg.DatabaseDSN,cfg.Manifest,cfg.CutoverSequence)
			if err!=nil{return err}
			defer writer.close()
			db=writer.db
			slog.Info("事件归档 ClickHouse 连接及表检查成功","cutover_sequence",cfg.CutoverSequence,"manifest_enabled",cfg.Manifest!="")
		} else {
			parsed,err:=bootstrap.ParseMySQLUTC(cfg.DatabaseDSN)
			if err!=nil || parsed.DBName=="" {return errors.New("必须配置包含数据库名称的事件归档 DSN（生产使用 config_center）")}
			db,err=bootstrap.OpenMySQL(bootstrap.MySQLConfig{DSN:cfg.DatabaseDSN,MaxOpenConns:5,MaxIdleConns:2,ConnMaxLifetime:"5m"})
			if err!=nil{return err}
			defer db.Close()
			if err:=db.PingContext(start);err!=nil{return fmt.Errorf("事件归档数据库连接失败: %w",err)}
			rows,err:=db.QueryContext(start,"SELECT id,channel_app_id,event_type,env,data FROM sdk_event_archive LIMIT 0")
			if err!=nil{return fmt.Errorf("请先执行事件归档建表 SQL: %w",err)}
			rows.Close()
			chatRows,err:=db.QueryContext(start,"SELECT id,channel_app_id,env,event_time_ms,chat_type,content,raw_data FROM sdk_chat_message LIMIT 0")
			if err!=nil{return fmt.Errorf("请先执行聊天消息归档建表 SQL: %w",err)}
			chatRows.Close()
			slog.Info("事件归档 MySQL 连接及表检查成功","database",parsed.DBName)
		}
		p,err=newPublisher(start,cfg.EventArchive,"middle-platform-sdk-event-worker",
			nats.DisconnectErrHandler(func(_ *nats.Conn,err error){ if err!=nil && ctx.Err()==nil {slog.Warn("事件归档 NATS 连接断开","error_type",fmt.Sprintf("%T",err))} }),
			nats.ReconnectHandler(func(_ *nats.Conn){slog.Info("事件归档 NATS 重连成功")}),
			nats.ClosedHandler(func(_ *nats.Conn){if ctx.Err()==nil {slog.Warn("事件归档 NATS 连接关闭")}}))
		if err!=nil{return err}
		defer p.Close()
		slog.Info("事件归档 NATS 连接及 Stream 检查成功","stream",cfg.EventArchive.Stream)
	}
	mux.HandleFunc("/health/ready",func(w http.ResponseWriter,r *http.Request){
		if cfg.Enabled {
			check,cancel:=context.WithTimeout(r.Context(),time.Second);defer cancel()
			if !ready.Load() || !p.conn.IsConnected() || db.PingContext(check)!=nil || (writer!=nil && writer.source!=nil && writer.source.PingContext(check)!=nil) {w.WriteHeader(503);return}
		}
		w.WriteHeader(200)
	})
	server:=&http.Server{Handler:mux,ReadHeaderTimeout:3*time.Second}
	defer server.Close()
	done:=make(chan error,1)
	go func(){done<-server.Serve(ln)}()
	if !cfg.Enabled {slog.Info("事件归档 Worker 已禁用，仅提供健康检查");select{case <-ctx.Done():return nil;case err:=<-done:return err}}
	js,err:=p.conn.JetStream()
	if err!=nil{return err}
	initCtx,cancel:=context.WithTimeout(ctx,10*time.Second)
	defer cancel()
	if writer!=nil && writer.boundary>0 {
		mainStream,err:=js.StreamInfo(cfg.EventArchive.Stream,nats.Context(initCtx))
		if err!=nil {return err}
		if writer.boundary>mainStream.State.LastSeq {return errors.New("cutoverSequence 超过主 Stream 末序号，请检查冻结点与集群")}
	}
	dlq:=&nats.StreamConfig{Name:deadLetterStream,Subjects:[]string{deadLetterSubject},Storage:nats.FileStorage,
		Retention:nats.LimitsPolicy,Discard:nats.DiscardNew,MaxBytes:cfg.EventArchive.MaxBytes,
		MaxMsgs:cfg.EventArchive.MaxMessages,MaxMsgSize:maxArchiveMessageBytes,Replicas:cfg.EventArchive.Replicas,
		Duplicates:2*time.Minute}
	info,err:=js.StreamInfo(deadLetterStream,nats.Context(initCtx))
	if errors.Is(err,nats.ErrStreamNotFound){
		info,err=js.AddStream(dlq,nats.Context(initCtx))
		if err!=nil {info,err=js.StreamInfo(deadLetterStream,nats.Context(initCtx))}
	}
	if err!=nil{return err}
	if info.Config.Storage!=nats.FileStorage||info.Config.Discard!=nats.DiscardNew||info.Config.Retention!=nats.LimitsPolicy||
		info.Config.Replicas!=cfg.EventArchive.Replicas||info.Config.MaxAge!=0||info.Config.MaxBytes!=dlq.MaxBytes||info.Config.MaxMsgs!=dlq.MaxMsgs||
		len(info.Config.Subjects)!=1||info.Config.Subjects[0]!=deadLetterSubject{return errors.New("DLQ Stream 配置不匹配")}
	consumer:=&nats.ConsumerConfig{Durable:durable,AckPolicy:nats.AckExplicitPolicy,DeliverPolicy:nats.DeliverAllPolicy,
		FilterSubject:cfg.EventArchive.Subject,AckWait:60*time.Second,MaxDeliver:-1,MaxAckPending:batchSize*4}
	if writer!=nil{consumer.AckWait=120*time.Second;consumer.MaxAckPending=20000}
	ci,err:=js.ConsumerInfo(cfg.EventArchive.Stream,durable,nats.Context(initCtx))
	if errors.Is(err,nats.ErrConsumerNotFound){
		ci,err=js.AddConsumer(cfg.EventArchive.Stream,consumer,nats.Context(initCtx))
		if err!=nil {ci,err=js.ConsumerInfo(cfg.EventArchive.Stream,durable,nats.Context(initCtx))}
	}
	if err!=nil{return err}
	if err := validateArchiveConsumer(ci, cfg.EventArchive); err != nil { return err }
	sub,err:=js.PullSubscribe(cfg.EventArchive.Subject,durable,nats.Bind(cfg.EventArchive.Stream,durable))
	if err!=nil{return err}
	defer sub.Unsubscribe()
	slog.Info("事件归档消费者初始化成功","stream",cfg.EventArchive.Stream,"consumer",durable,"storage",cfg.Storage,"max_ack_pending",ci.Config.MaxAckPending,"ack_wait",ci.Config.AckWait)
	ready.Store(true)
	defer ready.Store(false)
	stats:=&archiveStats{}
	stopStats:=startArchiveStats(stats,time.Minute)
	defer stopStats()
	if writer!=nil {
		err:=writer.run(ctx,sub,js,stats,&ready,done,retryDelay,ci.Config.MaxAckPending)
		if ctx.Err()!=nil && errors.Is(err,context.Canceled){return nil}
		return err
	}
	for ctx.Err()==nil {
		select{case err:=<-done:return err;default:}
		msgs,err:=sub.Fetch(batchSize,nats.MaxWait(500*time.Millisecond))
		if len(msgs)>0 {processBatch(ctx,db,js,msgs,retryDelay,stats)}
		if err!=nil&&!errors.Is(err,nats.ErrTimeout) && ctx.Err()==nil {
			stats.fetchFailed.Add(1)
			slog.Warn("归档拉取失败","error_type",fmt.Sprintf("%T",err))
			select{case <-ctx.Done():return nil;case <-time.After(time.Second):}
		}
	}
	return nil
}

// A durable pull consumer inherits the stream's replica count when Replicas is
// zero. Reject a lower explicit replica count rather than silently weakening HA.
func validateArchiveConsumer(ci *nats.ConsumerInfo, cfg settings.EventArchive) error {
	if ci == nil || ci.Config.AckPolicy != nats.AckExplicitPolicy ||
		ci.Config.MaxDeliver != -1 || ci.Config.FilterSubject != cfg.Subject ||
		ci.Config.DeliverSubject != "" || ci.Config.AckWait < 30*time.Second ||
		(ci.Config.Replicas != 0 && ci.Config.Replicas != cfg.Replicas) ||
		ci.Config.MemoryStorage {
		return errors.New("归档 Consumer 配置不匹配")
	}
	return nil
}

type archiveBatchEntry struct {msg *nats.Msg; record service.EventArchiveRecord}

func decodeRecord(raw []byte)(service.EventArchiveRecord,error) {
	var r service.EventArchiveRecord
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw,&fields)!=nil||len(fields)!=5{return r,ErrInvalidRecord}
	for _,key:=range []string{"id","channel_app_id","event_type","env","data"}{if fields[key]==nil{return r,ErrInvalidRecord}}
	if json.Unmarshal(raw,&r)!=nil{return r,ErrInvalidRecord}
	id,err:=hex.DecodeString(r.ID)
	if err!=nil||len(id)!=16||r.ChannelAppID<=0||len(r.EventType)==0||len(r.EventType)>128||
		(r.Env!="test"&&r.Env!="prod")||len(r.Data)==0||r.Data[0]!='{' {return r,ErrInvalidRecord}
	return r,nil
}

func batchSQL(entries []archiveBatchEntry)(string,[]any) {
	values:=make([]string,len(entries))
	args:=make([]any,0,len(entries)*5)
	for i,e:=range entries {
		r:=e.record
		values[i]="(?,?,?,?,?)"
		args=append(args,r.ID,r.ChannelAppID,r.EventType,r.Env,[]byte(r.Data))
	}
	return "INSERT INTO sdk_event_archive (id,channel_app_id,event_type,env,data) VALUES "+strings.Join(values,",")+" ON DUPLICATE KEY UPDATE id=id",args
}

func processBatch(ctx context.Context,db *sql.DB,js nats.JetStreamContext,msgs []*nats.Msg,retryDelay time.Duration, counters ...*archiveStats) {
	stats:=&archiveStats{}
	if len(counters)>0 && counters[0]!=nil {stats=counters[0]}
	stats.received.Add(uint64(len(msgs)))
	stats.batches.Add(1)
	archiveEntries:=make([]archiveBatchEntry,0,len(msgs))
	chatEntries:=make([]chatBatchEntry,0,len(msgs))
	for _,msg:=range msgs {
		r,err:=decodeRecord(msg.Data)
		if err!=nil {stats.invalid.Add(1);deadLetter(ctx,js,msg,"invalid_message",retryDelay,stats);continue}
		slog.Debug("事件归档收到消息","id",r.ID,"channel_app_id",r.ChannelAppID,"event_type",r.EventType,"env",r.Env)
		if r.EventType==chatEventType {
			chatRow,chatErr:=parseChatMessage(r)
			if chatErr!=nil {stats.invalid.Add(1);deadLetter(ctx,js,msg,"invalid_chat_message",retryDelay,stats);continue}
			chatEntries=append(chatEntries,chatBatchEntry{msg:msg,row:chatRow})
			continue
		}
		archiveEntries=append(archiveEntries,archiveBatchEntry{msg,r})
	}
	if len(archiveEntries)>0 {
		persistBatch(ctx,db,js,archiveEntries,batchSQL,
			func(e archiveBatchEntry)*nats.Msg{return e.msg},
			func(e archiveBatchEntry){ackArchived(e,stats)},
			retryDelay,stats)
	}
	if len(chatEntries)>0 {
		persistBatch(ctx,db,js,chatEntries,chatBatchSQL,
			func(e chatBatchEntry)*nats.Msg{return e.msg},
			func(e chatBatchEntry){ackMessage(e.msg,e.row.ID,e.row.ChannelAppID,chatEventType,e.row.Env,stats)},
			retryDelay,stats)
	}
}

func persistBatch[T any](ctx context.Context,db *sql.DB,js nats.JetStreamContext,entries []T,buildSQL func([]T)(string,[]any),getMsg func(T)*nats.Msg,ackEntry func(T),retryDelay time.Duration,stats *archiveStats) {
	if len(entries)==0 {return}
	writeCtx,cancel:=context.WithTimeout(ctx,10*time.Second)
	defer cancel()
	query,args:=buildSQL(entries)
	started:=time.Now()
	_,err:=db.ExecContext(writeCtx,query,args...)
	if err!=nil {
		stats.batchWriteFailed.Add(1)
		slog.Warn("事件归档数据库批量写入失败","count",len(entries),"duration_ms",time.Since(started).Milliseconds(),"error_type",fmt.Sprintf("%T",err),"mysql_error_code",mysqlErrorCode(err))
		// A failed multi-row INSERT can be caused by one record whose original JSON
		// MySQL cannot store. If the database is reachable, isolate records so one
		// poison payload cannot force otherwise valid events into the DLQ.
		if pingErr:=db.PingContext(writeCtx); pingErr!=nil {
			for _,e:=range entries { stats.failed.Add(1);retryDatabaseWrite(ctx,js,getMsg(e),retryDelay,stats) }
			return
		}
		for _,e:=range entries {
			singleQuery,singleArgs:=buildSQL([]T{e})
			if _,singleErr:=db.ExecContext(writeCtx,singleQuery,singleArgs...); singleErr==nil {
				stats.persisted.Add(1)
				ackEntry(e)
				continue
			}
			stats.failed.Add(1)
			retryDatabaseWrite(ctx,js,getMsg(e),retryDelay,stats)
		}
		return
	}
	// InnoDB commits the single multi-row statement before acknowledging any message.
	stats.persisted.Add(uint64(len(entries)))
	slog.Debug("事件归档批量写入成功","count",len(entries),"duration_ms",time.Since(started).Milliseconds())
	for _,e:=range entries {ackEntry(e)}
}

// Only log numeric driver codes; MySQL messages may contain raw event data.
func mysqlErrorCode(err error) uint16 {
	var mysqlErr *mysql.MySQLError
	if errors.As(err,&mysqlErr) {return mysqlErr.Number}
	return 0
}

func ackArchived(e archiveBatchEntry,stats *archiveStats) {
	ackMessage(e.msg,e.record.ID,e.record.ChannelAppID,e.record.EventType,e.record.Env,stats)
}

func ackMessage(msg *nats.Msg,id string,channelAppID int64,eventType,env string,stats *archiveStats) {
	if msg==nil {return}
	if err:=msg.AckSync(nats.AckWait(2*time.Second));err!=nil {
		stats.ackFailed.Add(1)
		slog.Warn("归档 ACK 失败，允许幂等重投","id",id,"error_type",fmt.Sprintf("%T",err))
		return
	}
	stats.acked.Add(1)
	slog.Debug("事件归档 ACK 成功","id",id,"channel_app_id",channelAppID,"event_type",eventType,"env",env)
}

func databaseRetryExhausted(delivered uint64) bool {
	return delivered >= retryLimit
}

func retryDatabaseWrite(ctx context.Context,js nats.JetStreamContext,msg *nats.Msg,retryDelay time.Duration,stats *archiveStats) {
	meta,metaErr:=msg.Metadata()
	if metaErr==nil&&databaseRetryExhausted(meta.NumDelivered) {
		deadLetter(ctx,js,msg,"database_write_failed",retryDelay,stats)
		return
	}
	nakArchive(msg,retryDelay,stats)
}

func nakArchive(msg *nats.Msg,retryDelay time.Duration,stats *archiveStats) {
	if err:=msg.NakWithDelay(retryDelay);err!=nil {stats.nakFailed.Add(1);slog.Warn("归档重投调度失败","error_type",fmt.Sprintf("%T",err));return}
	stats.retried.Add(1)
}

func deadLetter(ctx context.Context,js nats.JetStreamContext,msg *nats.Msg,reason string,retryDelay time.Duration,stats *archiveStats) {
	meta,err:=msg.Metadata()
	if err!=nil {stats.deadLetterFailed.Add(1);slog.Warn("归档死信元数据读取失败","reason",reason);nakArchive(msg,retryDelay,stats);return}
	dlq:=nats.NewMsg(deadLetterSubject)
	dlq.Data=msg.Data
	dlq.Header=nats.Header{}
	dlq.Header.Set("Nats-Msg-Id",fmt.Sprintf("%s-%d",meta.Stream,meta.Sequence.Stream))
	dlq.Header.Set("Archive-Failure",reason)
	originalTime:=msg.Header.Get("Archive-Original-Time")
	if originalTime=="" {originalTime=meta.Timestamp.UTC().Format(time.RFC3339Nano)}
	dlq.Header.Set("Archive-Original-Time",originalTime)
	publishCtx,cancel:=context.WithTimeout(ctx,2*time.Second)
	defer cancel()
	if _,err:=js.PublishMsg(dlq,nats.Context(publishCtx));err!=nil {
		stats.deadLetterFailed.Add(1)
		slog.Warn("归档死信转移失败，保留原消息","reason",reason,"stream_sequence",meta.Sequence.Stream,"error_type",fmt.Sprintf("%T",err))
		nakArchive(msg,retryDelay,stats);return
	}
	stats.deadLetter.Add(1)
	slog.Warn("事件归档转入死信队列","reason",reason,"stream_sequence",meta.Sequence.Stream,"delivered",meta.NumDelivered)
	if err:=msg.Ack();err!=nil {stats.deadLetterAckFailed.Add(1);slog.Warn("归档死信原消息 ACK 失败","stream_sequence",meta.Sequence.Stream,"error_type",fmt.Sprintf("%T",err))}
}
