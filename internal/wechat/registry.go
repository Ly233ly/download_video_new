package wechat

import (
	"sync"
	"time"
)

// MaxCandidates 是登记表上限（与参考实现一致）。它只防"离开页面后无限增长"，
// **不参与**当前视频判定——候选数量不是绑定证据（B-711、[06 §5.2]）。
const MaxCandidates = 500

// registryEntry 是一条已登记的候选及其最近更新时间。
type registryEntry struct {
	feed    Candidate
	updated time.Time
}

// Registry 是候选登记表：bridge 应答与 candidate / feed 事件**同源**（[06 §4.1]：
// 同一份登记表、同一组 variants[].id、同一顺序）。
//
// 并发：代理的每个连接都在自己的 goroutine 里，登记表必须自带锁。
type Registry struct {
	mu             sync.Mutex
	items          map[string]*registryEntry
	activeObjectID string
	activeVersion  int64
	observations   int
}

// NewRegistry 构造空登记表。
func NewRegistry() *Registry {
	return &Registry{items: make(map[string]*registryEntry, 8)}
}

// Upsert 登记或更新一条候选，返回**合并后**的候选（用于立即应答 bridge）。
//
// 合并规则：档位按 ID 并集（同一 ID 覆盖），标题/作者等只在新的非空时更新；
// 顺序按 [SortVariants] 重新排列，保证应答与事件顺序一致。
func (r *Registry) Upsert(feed Candidate) Candidate {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	entry, exists := r.items[feed.ObjectID]
	if !exists {
		if len(r.items) >= MaxCandidates {
			r.evictOldestLocked()
		}
		r.items[feed.ObjectID] = &registryEntry{feed: feed, updated: now}
		return feed
	}
	merged := entry.feed
	merged.NonceID = firstNonEmpty(feed.NonceID, merged.NonceID)
	merged.Title = firstNonEmpty(feed.Title, merged.Title)
	merged.Author = firstNonEmpty(feed.Author, merged.Author)
	merged.AuthorID = firstNonEmpty(feed.AuthorID, merged.AuthorID)
	if feed.CreatedAt > 0 {
		merged.CreatedAt = feed.CreatedAt
	}
	if feed.DurationMs > 0 {
		merged.DurationMs = feed.DurationMs
	}
	merged.Variants = mergeVariants(merged.Variants, feed.Variants)
	merged.Media = mergeMedia(merged.Media, feed.Media)
	entry.feed = merged
	entry.updated = now
	return merged
}

// Activate 处理一条 active 上报（[06 §4.1] 的 active 行）。
//
// 返回值依次是：候选、**accepted**（只表示"候选已知且 version 未过期"，不等于主进程
// 已确认绑定）、known（候选是否存在）。version 过期的上报不得把当前项改回旧值。
func (r *Registry) Activate(objectID string, version int64) (Candidate, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, exists := r.items[objectID]
	if !exists {
		return Candidate{}, false, false
	}
	if version > 0 && version < r.activeVersion {
		return entry.feed, false, true
	}
	r.activeObjectID = objectID
	if version > r.activeVersion {
		r.activeVersion = version
	}
	return entry.feed, true, true
}

// Get 取一条已登记的候选（不改变任何状态）。
func (r *Registry) Get(objectID string) (Candidate, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, exists := r.items[objectID]
	if !exists {
		return Candidate{}, false
	}
	return entry.feed, true
}

// Count 返回候选数（`state.candidateCount`）。
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.items)
}

// ActiveObjectID 返回当前绑定；无绑定时返回 nil（**不得**用空串冒充 null，[04 §3.3.6]）。
func (r *Registry) ActiveObjectID() *string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeObjectID == "" {
		return nil
	}
	active := r.activeObjectID
	return &active
}

// ActiveVersion 返回当前绑定版本（诊断与测试用）。
func (r *Registry) ActiveVersion() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeVersion
}

// Observe 累加页面内部观察计数（diagnostic 事件的 count 之和）。
func (r *Registry) Observe(count int) {
	if count <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.observations > 1<<30 {
		return
	}
	r.observations += count
}

// ObservationCount 返回观察计数（`state.observationCount`）。
func (r *Registry) ObservationCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.observations
}

// Reset 清空全部候选与绑定（B-721：停止捕获时必须清空未提交的 feed、签名与解密上下文）。
//
// 清空是**安全要求**而不是省内存：登记表里全是媒体地址、decodeKey 与 encfilekey。
func (r *Registry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = make(map[string]*registryEntry, 8)
	r.activeObjectID = ""
	r.activeVersion = 0
	r.observations = 0
}

// Snapshot 返回按登记顺序排列的候选副本（测试与诊断用；不含任何复制后的秘密）。
func (r *Registry) Snapshot() []Candidate {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Candidate, 0, len(r.items))
	for _, entry := range r.items {
		out = append(out, entry.feed)
	}
	return out
}

// evictOldestLocked 淘汰最久未更新的一条非当前候选（调用方必须持有锁）。
func (r *Registry) evictOldestLocked() {
	var oldestID string
	var oldest time.Time
	for objectID, entry := range r.items {
		if objectID == r.activeObjectID {
			continue
		}
		if oldestID == "" || entry.updated.Before(oldest) {
			oldestID, oldest = objectID, entry.updated
		}
	}
	if oldestID == "" {
		// 全部都是"当前项"（只有在候选数 ≤1 时才会出现）：淘汰任意一条，保持有界。
		for objectID := range r.items {
			oldestID = objectID
			break
		}
	}
	delete(r.items, oldestID)
}

func mergeVariants(existing, incoming []Variant) []Variant {
	byID := make(map[string]Variant, len(existing)+len(incoming))
	for _, variant := range existing {
		byID[variant.ID] = variant
	}
	for _, variant := range incoming {
		byID[variant.ID] = variant
	}
	merged := make([]Variant, 0, len(byID))
	for _, variant := range byID {
		merged = append(merged, variant)
	}
	SortVariants(merged)
	return merged
}

// mergeMedia 按地址去重：同一媒体项重复上报时保留最新的一份（签名可能刚轮换）。
func mergeMedia(existing, incoming []MediaSecret) []MediaSecret {
	merged := make([]MediaSecret, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing))
	for _, item := range existing {
		key := item.URL + item.URLToken
		index[key] = len(merged)
		merged = append(merged, item)
	}
	for _, item := range incoming {
		key := item.URL + item.URLToken
		if position, exists := index[key]; exists {
			merged[position] = item
			continue
		}
		index[key] = len(merged)
		merged = append(merged, item)
	}
	return merged
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
