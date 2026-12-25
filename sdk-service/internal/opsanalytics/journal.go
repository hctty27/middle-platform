// The writer exposes a prefix only after fsync. The reader only advances
// after all PubAcks in a bounded batch. Uncheckpointed ACKs may replay.
package opsanalytics

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/settings"
	contract "hitall.com/middle-platform/shared/opsanalytics"
)

type record struct {
	Subject string
	ID string
	Payload json.RawMessage
	At int64
}

type request struct {
	item queuedItem
	done chan error
}

type segment struct {
	path string
	size int64 // durable prefix, guarded by journal.mu
}

type journal struct {
	dir *os.File
	cfg settings.WAL
	input chan request
	wake chan struct{}
	mu sync.Mutex
	segments []*segment
	file *os.File // writer only
	seq uint64
	offset int64 // reader only
	used, pending, oldest atomic.Int64
	errors, retries, recovered atomic.Uint64
	lastAck atomic.Int64
	broken atomic.Bool
}

const headerSize = 12
var errCorrupt = errors.New("事件 WAL 记录损坏")
var errWALTimeout = errors.New("WAL 持久化确认超时，结果未知")

func frame(item queuedItem) ([]byte, error) {
	b, err := json.Marshal(record{item.subject, item.eventID, item.payload, time.Now().UnixMilli()})
	if err != nil { return nil, err }
	h := make([]byte, headerSize, headerSize+len(b))
	binary.BigEndian.PutUint32(h, uint32(len(b)))
	binary.BigEndian.PutUint32(h[4:], crc32.ChecksumIEEE(h[:4]))
	binary.BigEndian.PutUint32(h[8:], crc32.ChecksumIEEE(b))
	return append(h, b...), nil
}

func readFrame(f *os.File, off int64) (record, int64, error) {
	var h [headerSize]byte
	var r record
	if _, err := f.ReadAt(h[:], off); err != nil { return r, off, err }
	n := binary.BigEndian.Uint32(h[:])
	if n == 0 || n > 2*contract.MaxMessageBytes || crc32.ChecksumIEEE(h[:4]) != binary.BigEndian.Uint32(h[4:]) {
		return r, off, errCorrupt
	}
	b := make([]byte, n)
	if _, err := f.ReadAt(b, off+headerSize); err != nil { return r, off, err }
	if crc32.ChecksumIEEE(b) != binary.BigEndian.Uint32(h[8:]) || json.Unmarshal(b, &r) != nil ||
		len(r.ID) != 32 || r.Subject == "" || len(r.Payload) == 0 {
		return r, off, errCorrupt
	}
	return r, off+int64(n)+headerSize, nil
}

func openJournal(cfg settings.Analytics) (*journal, error) {
	w := cfg.WAL
	if err := os.MkdirAll(w.Directory, 0700); err != nil { return nil, err }
	parent, err := os.Open(filepath.Dir(w.Directory))
	if err != nil { return nil, err }
	err = parent.Sync()
	parent.Close()
	if err != nil { return nil, err }
	dir, err := os.Open(w.Directory)
	if err != nil { return nil, err }
	ok := false
	defer func(){ if !ok { dir.Close() } }()
	if err := lockDirectory(dir); err != nil { return nil, fmt.Errorf("锁定 WAL 目录: %w", err) }
	info, err := dir.Stat()
	if err != nil { return nil, err }
	if info.Mode().Perm()&0077 != 0 { return nil, errors.New("WAL 目录必须仅当前用户可读写") }
	j := &journal{dir:dir, cfg:w, input:make(chan request, queueCapacity), wake:make(chan struct{},1)}
	entries, err := os.ReadDir(w.Directory)
	if err != nil { return nil, err }
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".wal") {
			if !e.Type().IsRegular() { return nil, errCorrupt }
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	// Bind an existing queue to its stream so a config change cannot misroute replay.
	key := cfg.Stream + "\n" + cfg.SubjectPrefix
	meta := filepath.Join(w.Directory, "stream")
	prev, err := os.ReadFile(meta)
	if err != nil && !os.IsNotExist(err) { return nil, err }
	if len(names) == 0 {
		// If an operator moved a drained queue, a stale checkpoint must
		// never skip the beginning of a new sequence.
		if err := os.Remove(filepath.Join(w.Directory,"cursor")); err != nil && !os.IsNotExist(err) { return nil,err }
	}
	if string(prev) != key {
		if len(names) != 0 { return nil, errors.New("积压 WAL 与运营分析流不匹配") }
		if err := j.replace("stream", key); err != nil { return nil, err }
	}
	cursor, err := os.ReadFile(filepath.Join(w.Directory, "cursor"))
	if err != nil && !os.IsNotExist(err) { return nil, err }
	var head string
	var offset int64
	if err == nil {
		if _, e := fmt.Sscan(string(cursor), &head, &offset); e != nil || offset < 0 { return nil, errCorrupt }
	}
	for i, name := range names {
		if _, err := fmt.Sscanf(name,"%d.wal",&j.seq); err != nil || name != fmt.Sprintf("%020d.wal",j.seq) { return nil, errCorrupt }
		if name == head && i == 0 { j.offset = offset }
		if err := j.restore(name, i == len(names)-1); err != nil { return nil, fmt.Errorf("%s: %w", name, err) }
	}
	if err := dir.Sync(); err != nil { return nil, err }
	ok = true
	return j, nil
}

func (j *journal) replace(name, data string) error {
	path := filepath.Join(j.cfg.Directory, name)
	f, err := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil { return err }
	_, err = io.WriteString(f, data)
	if err == nil { err = f.Sync() }
	if e := f.Close(); err == nil { err = e }
	if err != nil { return err }
	if err = os.Rename(path+".tmp", path); err != nil { return err }
	return j.dir.Sync()
}

func (j *journal) restore(name string, tail bool) error {
	s := &segment{path:filepath.Join(j.cfg.Directory,name)}
	f, err := os.OpenFile(s.path, os.O_RDWR, 0600)
	if err != nil { return err }
	defer f.Close()
	info, err := f.Stat()
	if err != nil { return err }
	if len(j.segments) == 0 { s.size = j.offset }
	if s.size > info.Size() { return errCorrupt }
	for s.size < info.Size() {
		r, end, err := readFrame(f,s.size)
		if err == io.EOF && tail {
			// Only an incomplete, uncommitted suffix may be discarded.
			if err := f.Truncate(s.size); err != nil { return err }
			if err := f.Sync(); err != nil { return err }
			break
		}
		if err != nil { return err }
		if j.pending.Add(1) == 1 { j.oldest.Store(r.At) }
		j.recovered.Add(1)
		s.size = end
	}
	j.segments = append(j.segments,s)
	j.used.Add(s.size)
	return nil
}

func (j *journal) submit(item queuedItem) error {
	req := request{item,make(chan error,1)}
	select {
	case j.input <- req:
	default:
		return ErrQueueFull
	}
	// A stalled storage device must not indefinitely block platform forwarding.
	select {
	case err := <-req.done: return err
	case <-time.After(250*time.Millisecond):
		return errWALTimeout
	}
}

func (j *journal) signal() {
	select { case j.wake <- struct{}{}: default: }
}

func (j *journal) writeLoop() {
	defer func(){ if j.file != nil { j.file.Close() } }()
	interval, _ := time.ParseDuration(j.cfg.SyncInterval)
	for first := range j.input {
		batch := []request{first}
		size := len(first.item.payload)
		timer := time.NewTimer(interval)
	collect:
		for len(batch) < j.cfg.BatchSize && size < 512<<10 {
			select {
			case next, ok := <-j.input:
				if !ok { break collect }
				batch = append(batch,next)
				size += len(next.item.payload)
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()
		err := j.appendBatch(batch)
		if err != nil {
			n := j.errors.Add(1)
			if n == 1 || n&(n-1) == 0 { slog.Error("本地事件持久化失败","batches",n,"error",err) }
		}
		for _, req := range batch { req.done <- err }
	}
}

func (j *journal) appendBatch(batch []request) error {
	if j.broken.Load() { return errCorrupt }
	var buf []byte
	for _, req := range batch {
		b, err := frame(req.item)
		if err != nil { return err }
		buf = append(buf,b...)
	}
	n := int64(len(buf))
	if j.used.Load()+n > j.cfg.MaxBytes { return ErrQueueFull }
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil || j.segments[len(j.segments)-1].size+n > j.cfg.SegmentBytes {
		j.seq++
		path := filepath.Join(j.cfg.Directory,fmt.Sprintf("%020d.wal",j.seq))
		f, err := os.OpenFile(path,os.O_RDWR|os.O_CREATE|os.O_EXCL,0600)
		if err != nil { return err }
		if err = j.dir.Sync(); err != nil {
			f.Close()
			os.Remove(path)
			return err
		}
		if j.file != nil { j.file.Close() }
		j.file = f
		j.segments = append(j.segments,&segment{path:path})
	}
	s := j.segments[len(j.segments)-1]
	_, err := j.file.WriteAt(buf,s.size)
	if err == nil { err = j.file.Sync() }
	if err != nil {
		if j.file.Truncate(s.size) != nil || j.file.Sync() != nil { j.broken.Store(true) }
		return err
	}
	s.size += n
	j.used.Add(n)
	if j.pending.Add(int64(len(batch))) == int64(len(batch)) { j.oldest.Store(time.Now().UnixMilli()) }
	j.signal()
	return nil
}

// Only unlink a sealed segment once all records in it have been confirmed.
// Keeping the last segment also keeps sequence numbers monotonic on restart.
func (j *journal) next() (*segment, int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for len(j.segments) != 0 {
		s := j.segments[0]
		if j.offset < s.size { return s, s.size, nil }
		if len(j.segments) == 1 { break }
		if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) { return nil,0,err }
		if err := j.dir.Sync(); err != nil { return nil,0,err }
		j.segments = j.segments[1:]
		j.used.Add(-s.size)
		j.offset = 0
	}
	return nil,0,nil
}

type delivery struct {
	item queuedItem
	done chan struct{}
}

func (a *AsyncPublisher) sendLoop(ctx context.Context, cfg settings.Publisher, jobs <-chan delivery, s sink, connect func(context.Context)(sink,error)) {
	defer func(){ if s != nil { s.close() } }()
	initial, _ := time.ParseDuration(cfg.RetryInitial)
	limit, _ := time.ParseDuration(cfg.RetryMax)
	for job := range jobs {
		delay := initial
		for ctx.Err() == nil {
			var err error
			if s == nil { s, err = connect(ctx) }
			if err == nil && s != nil && s.publish(ctx,job.item) == nil {
				a.published.Add(1)
				a.wal.lastAck.Store(time.Now().Unix())
				job.done <- struct{}{}
				break
			}
			if s != nil { s.close(); s = nil }
			count := a.wal.retries.Add(1)
			if count == 1 || count&(count-1) == 0 { slog.Warn("运营分析投递失败，保留本地记录","retries",count) }
			select { case <-ctx.Done(): return; case <-time.After(delay): }
			delay = min(2*delay,limit)
		}
	}
}

func (j *journal) deliver(ctx context.Context, jobs chan<- delivery, s *segment, end int64) error {
	f, err := os.Open(s.path)
	if err != nil { return err }
	defer f.Close()
	done := make(chan struct{},j.cfg.BatchSize)
	n, start, pos := 0,j.offset,j.offset
	for pos < end && n < j.cfg.BatchSize && pos-start < 1<<20 {
		r, next, err := readFrame(f,pos)
		if err != nil { return err }
		if n == 0 { j.oldest.Store(r.At) }
		select {
		case jobs <- delivery{queuedItem{subject:r.Subject,eventID:r.ID,payload:r.Payload},done}:
		case <-ctx.Done(): return ctx.Err()
		}
		n++
		pos = next
	}
	for range n {
		select { case <-done: case <-ctx.Done(): return ctx.Err() }
	}
	j.offset = pos
	j.pending.Add(-int64(n))
	return nil
}

func (j *journal) replay(ctx context.Context, jobs chan<- delivery) {
	var dirty string
	var last time.Time
	flush := func() {
		if dirty == "" { return }
		if err := j.replace("cursor",dirty); err != nil {
			j.errors.Add(1)
			slog.Error("WAL 检查点更新失败，重启可能重投","error",err)
		} else { dirty = "" }
		last = time.Now()
	}
	defer flush()
	for ctx.Err() == nil {
		if time.Since(last) >= time.Second { flush() }
		s, end, err := j.next()
		if err == nil && s == nil {
			select {
			case <-ctx.Done(): return
			case <-j.wake:
			case <-time.After(time.Second):
			}
			continue
		}
		if err == nil { err = j.deliver(ctx,jobs,s,end) }
		if err == nil {
			dirty = fmt.Sprintf("%s %d",filepath.Base(s.path),j.offset)
			continue
		}
		if ctx.Err() != nil { return }
		n := j.errors.Add(1)
		if n == 1 || n&(n-1) == 0 { slog.Error("WAL 读取失败，保留原始记录","error",err) }
		select { case <-ctx.Done(): return; case <-time.After(time.Second): }
	}
}

func startJournal(cfg settings.Analytics, initial sink, connect func(context.Context)(sink,error)) (*AsyncPublisher,error) {
	j, err := openJournal(cfg)
	if err != nil { return nil,err }
	ctx, cancel := context.WithCancel(context.Background())
	a := &AsyncPublisher{
		wal:j, cancel:cancel, done:make(chan struct{}),
		roleSubject:contract.RoleSubject(cfg.SubjectPrefix),
		serverSubject:contract.ServerSubject(cfg.SubjectPrefix),
		chatSubject:contract.ChatSubject(cfg.SubjectPrefix),
	}
	jobs := make(chan delivery)
	var wg sync.WaitGroup
	for i := 0; i < cfg.Publisher.Workers; i++ {
		var conn sink
		if i == 0 { conn = initial }
		wg.Add(1)
		go func(){ defer wg.Done(); a.sendLoop(ctx,cfg.Publisher,jobs,conn,connect) }()
	}
	wg.Add(1)
	go func(){
		defer wg.Done()
		j.replay(ctx,jobs)
		close(jobs)
	}()
	go func(){
		j.writeLoop()
		// Stop after the last batch drains, or leave unconfirmed data on
		// disk when the shutdown deadline cancels ctx.
		for j.pending.Load() > 0 && ctx.Err() == nil {
			select { case <-ctx.Done(): case <-time.After(10*time.Millisecond): }
		}
		cancel()
		wg.Wait()
		j.dir.Close()
		close(a.done)
	}()
	return a,nil
}
