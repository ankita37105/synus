package memory

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// Keys resolves the user's hub-stored model keys for extraction. The hub key
// service (hubkeys.Service) satisfies it; it is declared here so this package
// does not import hubkeys.
type Keys interface {
	// Default returns the user's preferred hub-stored model key.
	Default(ctx context.Context, userID string) (secretID string, ok bool, err error)
	// Client returns a model client for the key and the key's default model.
	Client(ctx context.Context, userID, secretID string) (llm.Client, string, error)
}

// modelLister is optional on Keys: when present, extraction prefers a fast model
// of the key (llm.PickAuto short-chat order) over the key's default model.
type modelLister interface {
	Models(ctx context.Context, userID, secretID string) ([]string, error)
}

// ChunkDeleter drops one of the orchestrator's recall chunks (contracts.Store
// has it). Deleting a task_summary memory also drops the task's "sum:<task>"
// chunk so the summary does not live on in run context.
type ChunkDeleter interface {
	DeleteChunk(ctx context.Context, userID, chunkID string) error
}

// Config configures a Service. Store is required; Embedder nil = full-text only;
// Keys nil = no extraction; Chunks nil = the Store when it has DeleteChunk.
type Config struct {
	Store    Store
	Embedder contracts.Embedder
	Keys     Keys
	Chunks   ChunkDeleter

	QueueSize      int // pending background jobs (default 1024); a full queue drops jobs
	UserQueueShare int // pending background jobs per user (default 128); over it the user's jobs drop
	Workers        int // background workers (default 2)
	ExtractPerHour int // extraction calls per user per hour (default 60)
	EmbedParallel  int // concurrent request-path embeddings (default 4); a busy embedder means FTS only
	DailyMemories  int // memories a user may add per UTC day (default 2000), then ErrQuota
	DailyNotes     int // notes a user may add per UTC day (default 5000), then ErrQuota

	Logf func(format string, a ...any) // default log.Printf
}

// ErrQuota is returned by Add / AddNote when the user's daily cap is spent.
type ErrQuota struct{ Msg string }

func (e *ErrQuota) Error() string { return e.Msg }

// IsQuota reports whether err is a daily-cap error.
func IsQuota(err error) bool {
	var e *ErrQuota
	return errors.As(err, &e)
}

// chunkSumPrefix is orch's chunk id prefix of a task summary (orch/memory.go).
const chunkSumPrefix = "sum:"

// Budgets.
const (
	// SearchBudget is the hard limit of a node search: whatever is ready is returned.
	SearchBudget = 800 * time.Millisecond
	// queryEmbedBudget caps the wait for the query embedding; past it the search
	// runs full-text only.
	queryEmbedBudget = 400 * time.Millisecond
	// addEmbedBudget is how long Add waits for the embedding (so the store's cosine
	// dedup sees it) before leaving it to the background worker.
	addEmbedBudget = 250 * time.Millisecond
)

const (
	batchMax         = 32
	embedTextRunes   = 2000
	embedTimeout     = 30 * time.Second
	extractTimeout   = 45 * time.Second
	noKeyTTL         = 10 * time.Minute
	failTTL          = time.Hour // a failing extraction key/model is skipped this long
	pickTTL          = time.Hour
	backfillEvery    = 2 * time.Minute
	backfillLimit    = 64
	qcacheMax        = 512
	qcacheTTL        = 10 * time.Minute
	entitiesPerQuery = 5
	nodeOverfetch    = 4 // the store has no node filter: fetch more, filter here
)

// Service is the shared memory service. Create with New, then Start.
type Service struct {
	cfg      Config
	st       Store
	emb      contracts.Embedder
	embModel string
	logf     func(string, ...any)
	now      func() time.Time

	jobs     chan job
	embedSem chan struct{} // request-path embeddings in flight

	mu         sync.Mutex
	qcache     map[string]qEntry
	win        map[string]*window   // user -> extraction calls this hour
	skip       map[string]time.Time // user -> no extraction until (no key / failing key)
	picked     map[string]pickEntry // user -> extraction key + model
	pending    map[string]int       // user -> jobs queued, not yet taken by a worker
	extracting map[string]bool      // user -> an extraction call is in flight
	backlog    map[string][]job     // user -> extraction jobs waiting for that call
	daily      map[string]*dayCount // "kind:user" -> writes today
	started    bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type job struct {
	userID   string
	memoryID string
	kind     string // the memory's kind (extraction keeps file names only for MemFile)
	text     string
	embed    bool
	extract  bool
}

type qEntry struct {
	v   []float32
	exp time.Time
}

type window struct {
	start time.Time
	n     int
}

type dayCount struct {
	day string
	n   int
}

type pickEntry struct {
	secret, model string
	exp           time.Time
}

// New builds the service.
func New(cfg Config) *Service {
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 1024
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.ExtractPerHour <= 0 {
		cfg.ExtractPerHour = 60
	}
	if cfg.UserQueueShare <= 0 {
		cfg.UserQueueShare = 128
	}
	if cfg.EmbedParallel <= 0 {
		cfg.EmbedParallel = 4
	}
	if cfg.DailyMemories <= 0 {
		cfg.DailyMemories = 2000
	}
	if cfg.DailyNotes <= 0 {
		cfg.DailyNotes = 5000
	}
	if cfg.Chunks == nil {
		if cd, ok := any(cfg.Store).(ChunkDeleter); ok {
			cfg.Chunks = cd
		}
	}
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: cfg, st: cfg.Store, emb: cfg.Embedder, logf: logf, now: time.Now,
		jobs:     make(chan job, cfg.QueueSize),
		embedSem: make(chan struct{}, cfg.EmbedParallel),
		qcache:   map[string]qEntry{}, win: map[string]*window{},
		skip: map[string]time.Time{}, picked: map[string]pickEntry{},
		pending: map[string]int{}, extracting: map[string]bool{}, backlog: map[string][]job{},
		daily: map[string]*dayCount{},
		ctx:   ctx, cancel: cancel,
	}
	if s.emb != nil {
		s.embModel = ModelName(s.emb)
	}
	return s
}

// ModelName is the embed_model recorded for vectors of e.
func ModelName(e contracts.Embedder) string {
	if n, ok := e.(interface{ ModelName() string }); ok && n.ModelName() != "" {
		return n.ModelName()
	}
	t := strings.ToLower(fmt.Sprintf("%T", e))
	name := "local"
	switch {
	case strings.Contains(t, "onnx"):
		name = "local-minilm-l6-v2"
	case strings.Contains(t, "hash"):
		name = "local-hash"
	}
	return fmt.Sprintf("%s-%d", name, e.Dim())
}

// EmbedModel is the model name of this service's vectors ("" = no embedder).
func (s *Service) EmbedModel() string { return s.embModel }

// Start launches the background workers and the backfill sweep (idempotent).
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return
	}
	s.started = true
	for i := 0; i < s.cfg.Workers; i++ {
		s.wg.Add(1)
		go s.worker()
	}
	s.wg.Add(1)
	go s.backfill()
}

// Close stops the workers and waits for them. Pending jobs are dropped (the
// backfill picks their embeddings up after a restart).
func (s *Service) Close() {
	s.cancel()
	s.wg.Wait()
}

// ---- write path ----

// Add validates and stores a memory and returns its id (the existing id when the
// store found a duplicate). The embedding is tried for at most 250 ms (so the
// store's cosine dedup applies), else queued; result, decision and fact
// memories are queued for extraction. It never waits on the model.
func (s *Service) Add(ctx context.Context, m contracts.Memory) (string, bool, error) {
	if m.UserID == "" {
		return "", false, errors.New("memory: user is required")
	}
	m, err := normalize(m)
	if err != nil {
		return "", false, err
	}
	if !s.takeDaily("memory", m.UserID, s.cfg.DailyMemories) {
		return "", false, &ErrQuota{"the daily limit of new memories is reached; try again tomorrow"}
	}
	m.Embedding, m.EmbedModel = nil, ""
	if v := s.embedOne(ctx, m.Text, addEmbedBudget); v != nil {
		m.Embedding, m.EmbedModel = v, s.embModel
	}
	id, dup, err := s.st.AddMemory(ctx, m)
	if err != nil {
		return "", false, err
	}
	if dup {
		return id, true, nil // already embedded / extracted when it was first saved
	}
	j := job{userID: m.UserID, memoryID: id, kind: m.Kind, text: m.Text,
		embed:   s.emb != nil && m.Embedding == nil,
		extract: s.cfg.Keys != nil && extractKind(m.Kind) && m.Scope != contracts.MemScopeBot} // a bot-private memory never feeds the shared graph
	if j.embed || j.extract {
		s.enqueue(j)
	}
	return id, false, nil
}

// takeDaily counts one write of kind for the user today (UTC); false when the
// cap is spent.
func (s *Service) takeDaily(kind, userID string, limit int) bool {
	day := s.now().UTC().Format("2006-01-02")
	key := kind + ":" + userID
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.daily[key]
	if c == nil || c.day != day {
		if len(s.daily) > 20000 {
			for k, v := range s.daily {
				if v.day != day {
					delete(s.daily, k)
				}
			}
		}
		c = &dayCount{day: day}
		s.daily[key] = c
	}
	if c.n >= limit {
		return false
	}
	c.n++
	return true
}

// enqueue queues a background job unless the queue or the user's share of it
// is full (one user's flood cannot starve the others).
func (s *Service) enqueue(j job) {
	s.mu.Lock()
	if s.pending[j.userID] >= s.cfg.UserQueueShare {
		s.mu.Unlock()
		s.logf("memory: user %s has %d background jobs pending; dropped job for memory %s (embedding is backfilled, extraction skipped)",
			j.userID, s.cfg.UserQueueShare, j.memoryID)
		return
	}
	s.pending[j.userID]++
	s.mu.Unlock()
	select {
	case s.jobs <- j:
	default:
		s.donePending(j.userID, 1)
		s.logf("memory: background queue full; dropped job for memory %s (embedding is backfilled, extraction skipped)", j.memoryID)
	}
}

func (s *Service) donePending(userID string, n int) {
	s.mu.Lock()
	if s.pending[userID] -= n; s.pending[userID] <= 0 {
		delete(s.pending, userID)
	}
	s.mu.Unlock()
}

// ---- read path ----

// Query filters Search and List. NodeID is filtered here (the store has no
// node filter). Before pages List (unix ms on updated_at).
type Query struct {
	K         int
	ProjectID string
	NodeID    string
	Kinds     []string
	Before    int64
	// AllValid (List only) includes superseded memories.
	AllValid bool
	// Scope filters the user's own views (List and Search): "" = any,
	// contracts.MemScopeShared or contracts.MemScopeBot. BotID with Scope bot
	// (or alone on List) narrows to that bot's memories.
	Scope string
	// BotID: on List a filter (see Scope); on Search it scopes recall to a bot's
	// run: shared memories plus that bot's own (OwnOnly: its own only).
	BotID   string
	OwnOnly bool
}

// Result is a search answer. Partial is true when the budget ran out before
// every part finished (what was ready is returned).
type Result struct {
	Memories []contracts.Memory
	Entities []contracts.MemEntity
	Vector   bool // the query embedding took part
	Partial  bool
}

// filterScope keeps the memories of one scope ("" keeps all).
func filterScope(ms []contracts.Memory, scope string) []contracts.Memory {
	if scope == "" {
		return ms
	}
	out := ms[:0:0]
	for _, m := range ms {
		sc := m.Scope
		if sc == "" {
			sc = contracts.MemScopeShared
		}
		if sc == scope {
			out = append(out, m)
		}
	}
	return out
}

func filterNode(ms []contracts.Memory, node string, k int) []contracts.Memory {
	if node != "" {
		out := ms[:0:0]
		for _, m := range ms {
			if m.NodeID == node {
				out = append(out, m)
			}
		}
		ms = out
	}
	if k > 0 && len(ms) > k {
		ms = ms[:k]
	}
	return ms
}

// Search runs the recall within budget (<= 0: SearchBudget): the query embedding
// gets at most 400 ms (else full-text only), memories and entities run in
// parallel, and whatever is ready at the deadline is returned. An empty query
// returns the newest memories.
func (s *Service) Search(ctx context.Context, userID, query string, q Query, budget time.Duration) (Result, error) {
	if budget <= 0 {
		budget = SearchBudget
	}
	if q.K <= 0 {
		q.K = DefaultK
	}
	if q.K > MaxK {
		q.K = MaxK
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	query = strings.TrimSpace(query)

	entCh := make(chan []contracts.MemEntity, 1)
	if query != "" {
		go func() {
			es, err := s.st.SearchEntities(ctx, userID, query, entitiesPerQuery)
			if err != nil {
				es = nil
			}
			entCh <- es
		}()
	} else {
		entCh <- nil
	}

	var res Result
	opts := contracts.MemorySearch{K: q.K, ProjectID: q.ProjectID, IncludeGlobal: q.ProjectID != "", Kinds: q.Kinds, Expand: true, BotID: q.BotID, OwnOnly: q.OwnOnly}
	if q.Scope == contracts.MemScopeBot && q.BotID != "" {
		opts.OwnOnly = true
	}
	post := q.NodeID != "" || q.Scope != ""
	if post {
		opts.K = q.K * nodeOverfetch
	}
	var emb []float32
	if query != "" {
		emb = s.embedOne(ctx, query, min(queryEmbedBudget, budget/2))
	}
	if emb != nil {
		res.Vector = true
		opts.EmbedModel = s.embModel
	}

	type memOut struct {
		ms  []contracts.Memory
		err error
	}
	memCh := make(chan memOut, 1)
	go func() {
		ms, err := s.st.SearchMemories(ctx, userID, query, emb, opts)
		memCh <- memOut{ms, err}
	}()
	select {
	case mo := <-memCh:
		if mo.err != nil {
			if ctx.Err() == nil {
				return Result{}, mo.err
			}
			res.Partial = true
		}
		res.Memories = filterNode(filterScope(mo.ms, q.Scope), q.NodeID, q.K)
	case <-ctx.Done():
		res.Partial = true
	}
	select {
	case es := <-entCh:
		res.Entities = es
	case <-ctx.Done():
		res.Partial = true
	}
	return res, nil
}

// embedOne embeds text within limit, or returns nil. Query vectors are cached.
// At most Config.EmbedParallel embeddings run at once (a slot is held until
// the embedder returns, even past limit): when all are busy until limit the
// caller goes on without a vector.
func (s *Service) embedOne(ctx context.Context, text string, limit time.Duration) []float32 {
	if s.emb == nil || limit <= 0 {
		return nil
	}
	text = clipRunes(text, embedTextRunes)
	now := s.now()
	s.mu.Lock()
	if e, ok := s.qcache[text]; ok && now.Before(e.exp) {
		s.mu.Unlock()
		return e.v
	}
	s.mu.Unlock()
	ectx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	select {
	case s.embedSem <- struct{}{}:
	case <-ectx.Done():
		return nil
	}
	ch := make(chan []float32, 1)
	go func() {
		defer func() { <-s.embedSem }()
		vs, err := s.emb.Embed(ectx, []string{text})
		if err != nil || len(vs) != 1 || len(vs[0]) == 0 {
			ch <- nil
			return
		}
		ch <- vs[0]
	}()
	select {
	case v := <-ch:
		if v != nil {
			s.mu.Lock()
			if len(s.qcache) >= qcacheMax {
				s.qcache = map[string]qEntry{}
			}
			s.qcache[text] = qEntry{v: v, exp: now.Add(qcacheTTL)}
			s.mu.Unlock()
		}
		return v
	case <-ectx.Done():
		return nil // an embedder that ignores ctx finishes in the background
	}
}

// List browses memories (newest first).
func (s *Service) List(ctx context.Context, userID string, q Query) ([]contracts.Memory, error) {
	limit := q.K
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	l := contracts.MemoryList{ProjectID: q.ProjectID, Kinds: q.Kinds, Before: q.Before, Limit: limit, AllValid: q.AllValid, Scope: q.Scope, BotID: q.BotID}
	if q.NodeID != "" {
		l.Limit = min(limit*nodeOverfetch, 500)
	}
	ms, err := s.st.ListMemories(ctx, userID, l)
	if err != nil {
		return nil, err
	}
	return filterNode(ms, q.NodeID, limit), nil
}

// Delete removes one of the user's memories with what was derived from it
// (the store reopens what it superseded and drops its graph rows); a task
// summary also loses its run-context recall chunk.
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	m, err := s.st.GetMemory(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.st.DeleteMemory(ctx, userID, id); err != nil {
		return err
	}
	if m.Source == SourceTaskSummary && m.TaskID != "" && s.cfg.Chunks != nil {
		if err := s.cfg.Chunks.DeleteChunk(ctx, userID, chunkSumPrefix+m.TaskID); err != nil {
			s.logf("memory: drop summary chunk of task %s: %v", m.TaskID, err)
		}
	}
	return nil
}

// Entities searches the user's entities (empty query: most recently updated).
func (s *Service) Entities(ctx context.Context, userID, query string, limit int) ([]contracts.MemEntity, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return s.st.SearchEntities(ctx, userID, query, limit)
}

// Graph returns an entity (by id, or by exact name) with its neighbours and the
// current edges between them. A name that matches nothing is ErrNotFound.
func (s *Service) Graph(ctx context.Context, userID, entity string, limit int) (contracts.MemEntity, []contracts.MemEntity, []contracts.MemEdge, error) {
	var zero contracts.MemEntity
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	entity = strings.TrimSpace(entity)
	if entity == "" {
		return zero, nil, nil, &ErrInvalid{"entity is required"}
	}
	// Resolve the center: by id among the matches, else by exact name.
	cands, err := s.st.SearchEntities(ctx, userID, entity, 20)
	if err != nil {
		return zero, nil, nil, err
	}
	center, found := zero, false
	for _, c := range cands {
		if c.ID == entity || strings.EqualFold(c.Name, entity) {
			center, found = c, true
			break
		}
	}
	if !found {
		center = contracts.MemEntity{ID: entity}
	}
	ents, edges, err := s.st.Neighbours(ctx, userID, center.ID, 0, limit)
	if err != nil {
		return zero, nil, nil, err
	}
	if !found {
		// An id that SearchEntities (name match) did not return: the neighbours'
		// edges prove it is the user's; with none it is unknown.
		if len(edges) == 0 {
			return zero, nil, nil, contracts.ErrNotFound
		}
		center.Name = entity
	}
	return center, ents, edges, nil
}

// EntityMemories returns up to limit current memories behind an entity's edges,
// topped up by a search for its name.
func (s *Service) EntityMemories(ctx context.Context, userID string, e contracts.MemEntity, edges []contracts.MemEdge, limit int) []contracts.Memory {
	out := []contracts.Memory{}
	seen := map[string]bool{}
	for _, ed := range edges {
		if len(out) >= limit {
			break
		}
		if ed.MemoryID == "" || seen[ed.MemoryID] {
			continue
		}
		seen[ed.MemoryID] = true
		if m, err := s.st.GetMemory(ctx, userID, ed.MemoryID); err == nil {
			out = append(out, m)
		}
	}
	if len(out) < limit && strings.TrimSpace(e.Name) != "" {
		if res, err := s.Search(ctx, userID, e.Name, Query{K: min(limit, MaxK)}, time.Second); err == nil {
			for _, m := range res.Memories {
				if len(out) < limit && !seen[m.ID] {
					seen[m.ID] = true
					out = append(out, m)
				}
			}
		}
	}
	return out
}

// AddNote validates, sanitises and appends a note to a board; it returns the
// note id. AuthorKind other than NoteAuthorUser is stored as agent.
func (s *Service) AddNote(ctx context.Context, n contracts.Note) (string, error) {
	n.Text = SanitizeText(n.Text)
	if n.Text == "" {
		return "", &ErrInvalid{"text is required"}
	}
	if n.UserID == "" || n.BoardID == "" {
		return "", errors.New("memory: user and board are required")
	}
	n.Text = clipRunes(n.Text, MaxNoteRunes)
	n.Author = clipRunes(SanitizeLine(n.Author), MaxAuthorRunes)
	if n.AuthorKind != contracts.NoteAuthorUser {
		n.AuthorKind = contracts.NoteAuthorAgent
	}
	if !s.takeDaily("note", n.UserID, s.cfg.DailyNotes) {
		return "", &ErrQuota{"the daily limit of notes is reached; try again tomorrow"}
	}
	return s.st.AddNote(ctx, n)
}

// DeleteNote removes one note of the user's board.
func (s *Service) DeleteNote(ctx context.Context, userID, boardID, id string) error {
	return s.st.DeleteNote(ctx, userID, boardID, id)
}

// Notes lists a board (oldest first, at most limit of the newest).
func (s *Service) Notes(ctx context.Context, userID, boardID string, limit int) ([]contracts.Note, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return s.st.ListNotes(ctx, userID, boardID, limit)
}

// ---- background ----

func (s *Service) worker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case j := <-s.jobs:
			batch := []job{j}
		drain:
			for len(batch) < batchMax {
				select {
				case j2 := <-s.jobs:
					batch = append(batch, j2)
				default:
					break drain
				}
			}
			s.process(batch)
		}
	}
}

// process handles one batch, grouped by user (embedding first, then extraction).
func (s *Service) process(batch []job) {
	var order []string
	groups := map[string][]job{}
	for _, j := range batch {
		if _, ok := groups[j.userID]; !ok {
			order = append(order, j.userID)
		}
		groups[j.userID] = append(groups[j.userID], j)
	}
	for _, u := range order {
		s.donePending(u, len(groups[u]))
	}
	for _, u := range order {
		if s.ctx.Err() != nil {
			return
		}
		var emb, ext []job
		for _, j := range groups[u] {
			if j.embed {
				emb = append(emb, j)
			}
			if j.extract {
				ext = append(ext, j)
			}
		}
		s.embedJobs(emb)
		s.extractJobs(u, ext)
	}
}

func (s *Service) embedJobs(js []job) {
	if s.emb == nil || len(js) == 0 {
		return
	}
	texts := make([]string, len(js))
	for i, j := range js {
		texts[i] = clipRunes(j.text, embedTextRunes)
	}
	ctx, cancel := context.WithTimeout(s.ctx, embedTimeout)
	defer cancel()
	vs, err := s.emb.Embed(ctx, texts)
	if err != nil || len(vs) != len(js) {
		if len(js) == 1 {
			s.logf("memory: embed memory %s: %v (skipped)", js[0].memoryID, err)
			s.storeEmbedding(ctx, js[0].memoryID, nil)
			return
		}
		// One bad text must not fail its whole batch forever (the backfill
		// would pick the same batch again): embed one by one, skip failures.
		s.logf("memory: embed %d memories: %v (retrying one by one)", len(js), err)
		for _, j := range js {
			if s.ctx.Err() != nil {
				return
			}
			s.embedJobs([]job{j})
		}
		return
	}
	for i, j := range js {
		s.storeEmbedding(ctx, j.memoryID, vs[i])
	}
}

// storeEmbedding saves v for the memory; an empty or invalid v marks it
// skipped for this model so it leaves the backfill queue.
func (s *Service) storeEmbedding(ctx context.Context, id string, v []float32) {
	err := s.st.SetMemoryEmbedding(ctx, id, s.embModel, v)
	if err != nil && len(v) > 0 && !errors.Is(err, contracts.ErrNotFound) && ctx.Err() == nil {
		s.logf("memory: store embedding of %s: %v (skipped)", id, err)
		err = s.st.SetMemoryEmbedding(ctx, id, s.embModel, nil)
	}
	if err != nil && !errors.Is(err, contracts.ErrNotFound) {
		s.logf("memory: store embedding of %s: %v", id, err)
	}
}

// backfill embeds memories (of every user) that have no embedding of the
// current model: dropped jobs, failures, and rows from before a model change.
func (s *Service) backfill() {
	defer s.wg.Done()
	t := time.NewTicker(backfillEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.backfillOnce()
		}
	}
}

func (s *Service) backfillOnce() {
	if s.emb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, embedTimeout)
	ms, err := s.st.MemoriesMissingEmbedding(ctx, "", s.embModel, backfillLimit)
	cancel()
	if err != nil {
		s.logf("memory: backfill list: %v", err)
		return
	}
	js := make([]job, 0, len(ms))
	for _, m := range ms {
		js = append(js, job{userID: m.UserID, memoryID: m.ID, text: m.Text, embed: true})
	}
	for len(js) > 0 && s.ctx.Err() == nil {
		n := min(len(js), batchMax)
		s.embedJobs(js[:n])
		js = js[n:]
	}
}

// ---- extraction ----

// allowExtract takes one extraction call from the user's hourly allowance.
func (s *Service) allowExtract(userID string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if until, ok := s.skip[userID]; ok {
		if now.Before(until) {
			return false
		}
		delete(s.skip, userID)
	}
	w := s.win[userID]
	if w == nil || now.Sub(w.start) >= time.Hour {
		if len(s.win) > 10000 {
			s.win = map[string]*window{}
		}
		w = &window{start: now}
		s.win[userID] = w
	}
	if w.n >= s.cfg.ExtractPerHour {
		return false
	}
	w.n++
	return true
}

func (s *Service) skipUser(userID string, d time.Duration) {
	s.mu.Lock()
	s.skip[userID] = s.now().Add(d)
	delete(s.picked, userID)
	s.mu.Unlock()
}

// extractor resolves the model client for the user's extraction calls: the
// default hub key, and its fastest usable model when the key lists models.
func (s *Service) extractor(ctx context.Context, userID string) (llm.Client, string, bool) {
	keys := s.cfg.Keys
	s.mu.Lock()
	p, cached := s.picked[userID]
	s.mu.Unlock()
	if !cached || s.now().After(p.exp) {
		id, ok, err := keys.Default(ctx, userID)
		if err != nil || !ok {
			s.skipUser(userID, noKeyTTL) // no key: skip, look again later
			return nil, "", false
		}
		p = pickEntry{secret: id, exp: s.now().Add(pickTTL)}
		if ml, ok := keys.(modelLister); ok {
			lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			models, err := ml.Models(lctx, userID, id)
			cancel()
			if err == nil && len(models) > 0 {
				cands := make([]llm.Candidate, 0, len(models))
				for _, m := range models {
					cands = append(cands, llm.NewCandidate(id, "", m))
				}
				if best := llm.PickAuto(cands, llm.AutoRequest{Text: "extract entities"}); len(best) > 0 {
					p.model = best[0].Model
				}
			}
		}
		s.mu.Lock()
		s.picked[userID] = p
		s.mu.Unlock()
	}
	c, def, err := keys.Client(ctx, userID, p.secret)
	if err != nil {
		s.logf("memory: extraction key for user %s: %s", userID, llm.ScrubKeys(err.Error()))
		s.skipUser(userID, failTTL)
		return nil, "", false
	}
	model := p.model
	if model == "" {
		model = def
	}
	return c, model, model != ""
}

// extractBacklogMax caps the extraction jobs a user can have waiting behind
// their in-flight call.
const extractBacklogMax = 256

// extractJobs runs the user's extraction, at most one call in flight per user:
// a second worker reaching the same user hands its jobs to the one already
// extracting (which drains them before it lets go) instead of calling too.
func (s *Service) extractJobs(userID string, js []job) {
	if s.cfg.Keys == nil || len(js) == 0 {
		return
	}
	s.mu.Lock()
	if s.extracting[userID] {
		if room := extractBacklogMax - len(s.backlog[userID]); room > 0 {
			s.backlog[userID] = append(s.backlog[userID], js[:min(room, len(js))]...)
		} else {
			s.logf("memory: extraction backlog of user %s full; dropped %d jobs", userID, len(js))
		}
		s.mu.Unlock()
		return
	}
	s.extracting[userID] = true
	s.mu.Unlock()
	for {
		s.extractOnce(userID, js)
		s.mu.Lock()
		js = s.backlog[userID]
		delete(s.backlog, userID)
		if len(js) == 0 || s.ctx.Err() != nil {
			delete(s.extracting, userID)
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}

func (s *Service) extractOnce(userID string, js []job) {
	var chunks []chunk
	for _, j := range js {
		parts := splitChunks(j.text, chunkMaxChars)
		if len(parts) > maxChunksPerMem {
			parts = parts[:maxChunksPerMem]
		}
		for _, p := range parts {
			chunks = append(chunks, chunk{memoryID: j.memoryID, kind: j.kind, text: p})
		}
	}
	for len(chunks) > 0 && s.ctx.Err() == nil {
		n := min(len(chunks), chunksPerCall)
		part := chunks[:n]
		chunks = chunks[n:]
		if !s.allowExtract(userID) {
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, extractTimeout)
		c, model, ok := s.extractor(ctx, userID)
		if !ok {
			cancel()
			return
		}
		x, err := callExtractor(ctx, c, model, part)
		if err != nil {
			cancel()
			s.logf("memory: extraction for user %s (model %s): %s", userID, model, llm.ScrubKeys(err.Error()))
			var le *llm.Error
			if errors.As(err, &le) && (le.Status == 401 || le.Status == 402 || le.Status == 403 || le.Status == 404) {
				s.skipUser(userID, failTTL) // bad key or model: stop for an hour
				return
			}
			continue
		}
		s.apply(ctx, userID, part, x)
		cancel()
	}
}

// apply writes one extraction: entities, mentions and edges; a newer value of an
// exclusive (single-valued) relation closes the older edges and supersedes the
// fact/preference memories they came from.
func (s *Service) apply(ctx context.Context, userID string, chunks []chunk, x extraction) {
	x = dropNoiseEntities(x, chunks)
	memOf := func(i int) string {
		if i >= 1 && i <= len(chunks) {
			return chunks[i-1].memoryID
		}
		return ""
	}
	ids := map[string]string{} // lower name/alias -> entity id
	mentioned := map[[2]string]bool{}
	trustCache := map[string]int{}
	// trust of a memory's source (0 = unknown / gone).
	trust := func(memID string) int {
		if memID == "" {
			return 0
		}
		if t, ok := trustCache[memID]; ok {
			return t
		}
		t := 0
		if m, err := s.st.GetMemory(ctx, userID, memID); err == nil {
			t = contracts.MemoryTrust(m.Source)
		}
		trustCache[memID] = t
		return t
	}
	mention := func(memID, entID string) {
		if memID == "" || entID == "" || mentioned[[2]string{memID, entID}] {
			return
		}
		mentioned[[2]string{memID, entID}] = true
		if err := s.st.LinkMention(ctx, userID, memID, entID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
			s.logf("memory: mention %s/%s: %v", memID, entID, err)
		}
	}
	upsert := func(e contracts.MemEntity) string {
		if id, ok := ids[strings.ToLower(e.Name)]; ok {
			return id
		}
		e.UserID = userID
		if e.Type == "other" && e.Summary == "" {
			// A bare relation endpoint: reuse an existing entity of that name (any
			// type) instead of creating an "other" twin of it.
			if cands, err := s.st.SearchEntities(ctx, userID, e.Name, 10); err == nil {
				for _, c := range cands {
					match := strings.EqualFold(c.Name, e.Name)
					for _, a := range c.Aliases {
						match = match || strings.EqualFold(a, e.Name)
					}
					if match {
						ids[strings.ToLower(e.Name)] = c.ID
						return c.ID
					}
				}
			}
		}
		out, err := s.st.UpsertEntity(ctx, e)
		if err != nil || out.ID == "" {
			s.logf("memory: upsert entity for user %s: %v", userID, err)
			return ""
		}
		ids[strings.ToLower(e.Name)] = out.ID
		for _, a := range e.Aliases {
			ids[strings.ToLower(a)] = out.ID
		}
		return out.ID
	}
	for _, e := range x.Entities {
		// The summary is tied to the memory it came from (deleting that memory
		// clears it); one that cannot be attributed is dropped, and a summary
		// from a less trusted memory never replaces one the user's memory gave.
		summary, summaryMem := e.Summary, ""
		switch {
		case len(e.Chunks) > 0:
			summaryMem = memOf(e.Chunks[0])
		case len(chunks) == 1:
			summaryMem = chunks[0].memoryID
		}
		if summaryMem == "" {
			summary = ""
		}
		if summary != "" {
			if cur, ok := s.findEntity(ctx, userID, e.Name, e.Type); ok && cur.SummaryMemoryID != "" &&
				cur.SummaryMemoryID != summaryMem && trust(cur.SummaryMemoryID) > trust(summaryMem) {
				summary, summaryMem = "", ""
			}
		}
		id := upsert(contracts.MemEntity{Name: e.Name, Type: e.Type, Summary: summary, SummaryMemoryID: summaryMem, Aliases: e.Aliases})
		for _, ci := range e.Chunks {
			mention(memOf(ci), id)
		}
		if len(e.Chunks) == 0 && len(chunks) == 1 {
			mention(chunks[0].memoryID, id)
		}
	}
	now := s.now().UnixMilli()
	for _, r := range x.Relations {
		src := upsert(contracts.MemEntity{Name: r.Src, Type: "other"})
		dst := upsert(contracts.MemEntity{Name: r.Dst, Type: "other"})
		if src == "" || dst == "" {
			continue
		}
		memID := memOf(r.Chunk)
		if memID == "" {
			memID = chunks[0].memoryID
		}
		mention(memID, src)
		mention(memID, dst)
		edgeID, err := s.st.AddEdge(ctx, contracts.MemEdge{UserID: userID, Src: src, Dst: dst, Rel: r.Rel, MemoryID: memID, ValidFrom: now})
		if err != nil {
			s.logf("memory: add edge for user %s: %v", userID, err)
			continue
		}
		if r.Exclusive {
			s.supersede(ctx, userID, src, dst, r.Rel, edgeID, memID, trust)
		}
	}
}

// findEntity returns the user's entity of exactly that name and type.
func (s *Service) findEntity(ctx context.Context, userID, name, typ string) (contracts.MemEntity, bool) {
	cands, err := s.st.SearchEntities(ctx, userID, name, 10)
	if err != nil {
		return contracts.MemEntity{}, false
	}
	for _, c := range cands {
		if c.Type == typ && strings.EqualFold(strings.Join(strings.Fields(c.Name), " "), strings.Join(strings.Fields(name), " ")) {
			return c, true
		}
	}
	return contracts.MemEntity{}, false
}

// supersede closes the user's other current src -rel-> * edges (a newer value
// replaced them) and supersedes the fact / preference memories they came from.
// Only a memory at least as trusted as the old one may do that: an agent's
// memory never closes what the user's memory said (contracts.MemoryTrust).
func (s *Service) supersede(ctx context.Context, userID, src, dst, rel, keepEdge, newMem string, trust func(string) int) {
	_, edges, err := s.st.Neighbours(ctx, userID, src, 0, 200)
	if err != nil {
		s.logf("memory: supersede lookup for user %s: %v", userID, err)
		return
	}
	for _, e := range edges {
		if e.ID == keepEdge || e.Src != src || e.Rel != rel || e.Dst == dst || e.ValidTo != 0 {
			continue
		}
		if e.MemoryID != "" && e.MemoryID != newMem && trust(e.MemoryID) > trust(newMem) {
			continue // a less trusted memory may not retire this one
		}
		if err := s.st.InvalidateEdge(ctx, userID, e.ID, 0); err != nil {
			s.logf("memory: invalidate edge %s: %v", e.ID, err)
			continue
		}
		if e.MemoryID == "" || e.MemoryID == newMem {
			continue
		}
		old, err := s.st.GetMemory(ctx, userID, e.MemoryID)
		if err != nil || old.ValidTo != 0 || (old.Kind != contracts.MemFact && old.Kind != contracts.MemPreference) {
			continue
		}
		if err := s.st.SupersedeMemory(ctx, userID, old.ID, newMem); err != nil && !errors.Is(err, contracts.ErrConflict) {
			s.logf("memory: supersede memory %s: %v", old.ID, err)
		}
	}
}
