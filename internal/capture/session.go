package capture

import (
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 会话内存（[06 §4.1]、B-721、B-722）。
//
// 这里持有**唯一一份**媒体地址、请求头与解密键。三条硬规则：
//   - 不落盘：进程退出即消失，"重启后能否继续"由 [05 §9] 的 context_expired 处理；
//   - 不进日志：所有含秘密的结构都有遮蔽的 String（[wechat.MediaSecret] 等）；
//   - 不经协议：父↔子只传两个 ID（[04 §5.7]），对外只给 [CandidateView] 投影。
//
// 候选 ID 与 objectId 是**同一个标识**（接缝约定，见 [CandidateView] 的注释）：
// 因此 `downloadRequest` 的 objectId 与绑定层的 candidateId 查的是同一份登记。

const (
	// maxAlternativeURLs 是登记的同资产地址上限（[06 §8.2]）：重试只需要几个备选，
	// 无上限会让一条视频的所有签名地址常驻内存。
	maxAlternativeURLs = 8
)

// session 是一次捕获会话的候选登记表。
type session struct {
	mu       sync.Mutex
	records  map[string]*candidateRecord
	order    []string
	observed int
}

// candidateRecord 是一条候选的全部内存状态：视图字段 + 只驻内存的媒体信息。
type candidateRecord struct {
	id         string
	title      string
	author     string
	authorID   string
	durationMs int64
	createdAt  time.Time
	updatedAt  time.Time
	sequence   int

	variants []wechat.Variant
	media    []wechat.MediaSecret
}

// candidateSnapshot 是锁外使用的只读拷贝（切片已复制）。
type candidateSnapshot struct {
	id         string
	title      string
	author     string
	authorID   string
	durationMs int64
	createdAt  time.Time
	updatedAt  time.Time
	variants   []wechat.Variant
	media      []wechat.MediaSecret
}

func newSession() *session {
	return &session{records: make(map[string]*candidateRecord)}
}

// upsert 登记或更新一条候选（`candidate` 事件，[04 §5.3]）。
//
// 同一 `objectId` 的重复上报是**常态**（页面会多次读到同一 feed）：变体与媒体项
// 按各自标识合并，而不是整条覆盖——否则后到的部分响应会让先前的档位凭空消失，
// 表现为"候选还在、档位却提交不了"。
func (s *session) upsert(candidate wechat.Candidate, now time.Time) {
	id := strings.TrimSpace(candidate.ObjectID)
	if id == "" {
		// 没有 objectId 的候选无法成为身份（[06 §5]：不得按"最后到达的一条"猜测）。
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	record, ok := s.records[id]
	if !ok {
		record = &candidateRecord{id: id}
		s.records[id] = record
		s.order = append(s.order, id)
	}
	record.sequence++
	record.updatedAt = now

	if title := strings.TrimSpace(candidate.Title); title != "" {
		record.title = title
	}
	if author := strings.TrimSpace(candidate.Author); author != "" {
		record.author = author
	}
	if authorID := strings.TrimSpace(candidate.AuthorID); authorID != "" {
		record.authorID = authorID
	}
	if candidate.DurationMs > 0 {
		record.durationMs = candidate.DurationMs
	}
	if candidate.CreatedAt > 0 {
		record.createdAt = time.UnixMilli(candidate.CreatedAt)
	}

	record.variants = mergeVariants(record.variants, candidate.Variants)
	record.media = mergeMedia(record.media, candidate.Media)
}

// mergeVariants 按档位 ID 合并（后到的同 ID 覆盖），并保持 [06 §6.2] 的偏好降序。
//
// 顺序是语义的一部分：默认档取第一个匹配项（[wechat.BridgeCandidate]），
// 桌面默认档必须与页内默认档是同一个。
func mergeVariants(existing, incoming []wechat.Variant) []wechat.Variant {
	merged := make([]wechat.Variant, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing)+len(incoming))
	add := func(variant wechat.Variant) {
		if strings.TrimSpace(variant.ID) == "" {
			return
		}
		if position, found := index[variant.ID]; found {
			merged[position] = variant
			return
		}
		index[variant.ID] = len(merged)
		merged = append(merged, variant)
	}
	for _, variant := range existing {
		add(variant)
	}
	for _, variant := range incoming {
		add(variant)
	}
	wechat.SortVariants(merged)
	return merged
}

// mergeMedia 按"地址 + 令牌"合并媒体项：同一地址重复上报只保留一份，
// 但新上报里的解密键与请求头以**后到者**为准（页面重新签发的值更可信）。
func mergeMedia(existing, incoming []wechat.MediaSecret) []wechat.MediaSecret {
	merged := make([]wechat.MediaSecret, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing)+len(incoming))
	key := func(item wechat.MediaSecret) string { return item.URL + "\x00" + item.URLToken }
	add := func(item wechat.MediaSecret) {
		identity := key(item)
		if identity == "\x00" {
			return
		}
		if position, found := index[identity]; found {
			merged[position] = item
			return
		}
		index[identity] = len(merged)
		merged = append(merged, item)
	}
	for _, item := range existing {
		add(item)
	}
	for _, item := range incoming {
		add(item)
	}
	return merged
}

// count 返回登记的候选数。
func (s *session) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

// observe 累加页面内部观察计数（诊断用，[04 §3.3.6] 的 observationCount）。
func (s *session) observe(delta int) {
	if delta <= 0 {
		return
	}
	s.mu.Lock()
	s.observed += delta
	s.mu.Unlock()
}

// setObserved 用子进程上报的累计值覆盖（取较大者，避免诊断事件回退计数）。
func (s *session) setObserved(total int) {
	if total <= 0 {
		return
	}
	s.mu.Lock()
	if total > s.observed {
		s.observed = total
	}
	s.mu.Unlock()
}

// observedCount 返回观察计数。
func (s *session) observedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observed
}

// title 返回候选标题（空串表示未知）。
func (s *session) title(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.records[id]; ok {
		return record.title
	}
	return ""
}

// views 投影成桌面视图（[04 §3.3.7]），按 `updatedAt` 降序。
func (s *session) views() []CandidateView {
	s.mu.Lock()
	defer s.mu.Unlock()

	records := make([]*candidateRecord, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].updatedAt.Equal(records[j].updatedAt) {
			return records[i].updatedAt.After(records[j].updatedAt)
		}
		return records[i].sequence > records[j].sequence
	})

	views := make([]CandidateView, 0, len(records))
	for _, record := range records {
		views = append(views, projectCandidate(record))
	}
	return views
}

// view 投影**单条**候选（[04 §3.3.7]），找不到返回 false。
//
// `captureCandidate` 事件（[04 §4.1]）推的就是它：与 [session.views] 走同一个投影，
// 事件载荷与重取结果因此不会各说各话。
func (s *session) view(id string) (CandidateView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	if !ok {
		return CandidateView{}, false
	}
	return projectCandidate(record), true
}

// projectCandidate 把一条内存登记投影成桌面视图。**不含**地址、解密键与任何秘密。
func projectCandidate(record *candidateRecord) CandidateView {
	variants := make([]VariantView, 0, len(record.variants))
	for _, variant := range record.variants {
		variants = append(variants, VariantView{
			ID:           variant.ID,
			QualityLabel: variant.QualityLabel,
			Width:        variant.Width,
			Height:       variant.Height,
			FileSize:     variant.FileSize,
			Format:       variant.Format,
			DeliverySpec: variant.DeliverySpec,
			IsOriginal:   variant.IsOriginal,
			Bitrate:      variant.Bitrate,
			Encrypted:    variant.Encrypted,
		})
	}
	return CandidateView{
		ID:           record.id,
		ObjectID:     record.id,
		Title:        record.title,
		Author:       record.author,
		AuthorID:     record.authorID,
		DurationMs:   record.durationMs,
		CreatedAt:    formatTime(record.createdAt),
		UpdatedAt:    formatTime(record.updatedAt),
		VariantCount: len(variants),
		Variants:     variants,
	}
}

// snapshot 取一条候选的只读拷贝（找不到返回 false）。
func (s *session) snapshot(id string) (candidateSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	if !ok {
		return candidateSnapshot{}, false
	}
	copied := candidateSnapshot{
		id:         record.id,
		title:      record.title,
		author:     record.author,
		authorID:   record.authorID,
		durationMs: record.durationMs,
		createdAt:  record.createdAt,
		updatedAt:  record.updatedAt,
	}
	if len(record.variants) > 0 {
		copied.variants = append([]wechat.Variant(nil), record.variants...)
	}
	if len(record.media) > 0 {
		copied.media = append([]wechat.MediaSecret(nil), record.media...)
	}
	return copied, true
}

// resolve 从会话里取出建计划所需的资源（[04 §3.2]：地址与解密上下文不经前端）。
//
// 三条拒绝：候选不存在、档位不存在、档位对应的媒体项不唯一（[06 §5.3]：
// 共用路径靠 `encfilekey` 区分，无法唯一确定时**不得猜测**）。
func (s *session) resolve(candidateID, variantID, sessionID string) (CandidateSource, error) {
	record, ok := s.snapshot(strings.TrimSpace(candidateID))
	if !ok {
		return CandidateSource{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "候选不存在或已过期，请重新进入视频号页面",
		}
	}

	variant, ok := pickVariant(record.variants, variantID)
	if !ok {
		return CandidateSource{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "该画质档位已不可用，请刷新候选后重试",
		}
	}

	item, ok := pickMedia(record.media, variant)
	if !ok {
		return CandidateSource{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "无法唯一定位该画质档位对应的媒体地址",
		}
	}

	base := strings.TrimSpace(item.URL) + item.URLToken
	if strings.TrimSpace(item.URL) == "" {
		return CandidateSource{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "该候选没有可用的媒体地址",
		}
	}

	mediaURL, err := variantURL(base, variant)
	if err != nil {
		return CandidateSource{}, err
	}

	spec := strings.TrimSpace(variant.DeliverySpec)
	if spec == "" {
		spec = strings.TrimSpace(variant.Format)
	}

	declaredSize := item.FileSize
	if declaredSize <= 0 {
		declaredSize = variant.FileSize
	}

	return CandidateSource{
		MediaURL:     mediaURL,
		Headers:      copyHeaders(item.Headers),
		DecodeKey:    item.DecodeKey,
		DeclaredSize: declaredSize,
		SessionID:    sessionID,
		Spec:         spec,
		ObjectID:     record.id,
		Title:        record.title,
		Author:       record.author,
		DurationMs:   firstPositive64(record.durationMs, variant.DurationMs),
		VariantID:    variant.ID,
		IsOriginal:   variant.IsOriginal,
		DeliverySpec: variant.DeliverySpec,
		Width:        variant.Width,
		Height:       variant.Height,
		Format:       variant.Format,
		Bitrate:      variant.Bitrate,
		Encrypted:    variant.Encrypted,
		// [06 §8.2]：同一签名资产的其他内存地址，随计划上下文交给下载层有界重试。
		AlternativeURLs: alternativeURLs(base, item, record.media),
	}, nil
}

// pickVariant 按 `variantId` 取档位；空串时按 [06 §6.2] 选默认档。
//
// 顺序已由 [wechat.SortVariants] 排好（子进程与桌面同一套），因此"第一个"就是默认档；
// 这里仍显式先找原画，避免将来排序变化时默认档静默改变（[06 §6.2] 的第一条）。
func pickVariant(variants []wechat.Variant, variantID string) (wechat.Variant, bool) {
	wanted := strings.TrimSpace(variantID)
	if wanted != "" {
		for _, variant := range variants {
			if variant.ID == wanted {
				// 原画档位由 feature-gate 控制（[06 §6.7] G3），本轮不产生原画，
				// 但真出现了也不允许走"声明式原画"——这里靠 IsOriginal 显式拒绝。
				return variant, !variant.IsOriginal
			}
		}
		return wechat.Variant{}, false
	}
	for _, variant := range variants {
		if variant.IsOriginal {
			continue
		}
		if variant.DeliverySpec != "" {
			return variant, true
		}
	}
	if len(variants) > 0 && !variants[0].IsOriginal {
		return variants[0], true
	}
	return wechat.Variant{}, false
}

// pickMedia 定位档位对应的媒体项。
//
// 单媒体项是绝大多数情况；多条时按声明分辨率与声明字节数收敛，
// 仍不唯一则**拒绝**——"共用 CDN 路径"猜错的代价是下载到相邻视频（[06 §5.3]）。
func pickMedia(media []wechat.MediaSecret, variant wechat.Variant) (wechat.MediaSecret, bool) {
	usable := make([]wechat.MediaSecret, 0, len(media))
	for _, item := range media {
		if strings.TrimSpace(item.URL) != "" {
			usable = append(usable, item)
		}
	}
	if len(usable) == 0 {
		return wechat.MediaSecret{}, false
	}
	if len(usable) == 1 {
		return usable[0], true
	}

	matches := make([]wechat.MediaSecret, 0, len(usable))
	for _, item := range usable {
		if variant.Width > 0 && item.Width > 0 && item.Width != variant.Width {
			continue
		}
		if variant.Height > 0 && item.Height > 0 && item.Height != variant.Height {
			continue
		}
		if variant.FileSize > 0 && item.FileSize > 0 && item.FileSize != variant.FileSize {
			continue
		}
		matches = append(matches, item)
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return wechat.MediaSecret{}, false
}

// variantURL 由媒体基址与档位得到**可请求**的地址。
//
// 原画档位（[06 §6.7]）本轮不可提交：它要求"URL + decode_key + feed 声明大小"
// 同响应配对并双验真，而声明式原画是明令禁止的（B-715、[06 §6.6] 教训 1）。
func variantURL(base string, variant wechat.Variant) (string, error) {
	if variant.IsOriginal {
		return "", &Error{
			Code:    wechat.CodePlanRejected,
			Message: "原画档位本轮不可提交，请选择明确档",
		}
	}
	spec := strings.TrimSpace(variant.DeliverySpec)
	if spec == "" {
		return base, nil
	}
	return withDeliverySpec(base, spec), nil
}

// withDeliverySpec 把地址上的档位选择参数替换成 spec。
//
// **必须与 [wechat] 里子进程构造档位地址的规则逐字一致**（大小写不敏感、只出现一次、
// 其余查询段逐字保留）：重新编码整个查询串会改动 CDN 签名参数，直接把请求打成 400
// （[06 §6.6]、[06 §9] 的「合成地址必失败」行）。
//
// TODO(接缝)：这段规则目前在两处（子进程的档位构造与本文件）。等 internal/wechat
// 的负责人愿意导出该函数时应合并为一处（见交付说明的「需要父会话补的文档位置」）。
func withDeliverySpec(raw string, spec string) string {
	fragment := ""
	if hash := strings.IndexByte(raw, '#'); hash >= 0 {
		fragment = raw[hash:]
		raw = raw[:hash]
	}
	base, query, hasQuery := strings.Cut(raw, "?")
	segments := make([]string, 0, 8)
	if hasQuery {
		for _, segment := range strings.Split(query, "&") {
			if segment == "" {
				continue
			}
			name, _, _ := strings.Cut(segment, "=")
			if strings.EqualFold(name, deliverySelectorName) {
				continue
			}
			segments = append(segments, segment)
		}
	}
	segments = append(segments, deliverySelectorName+"="+url.QueryEscape(spec))
	return base + "?" + strings.Join(segments, "&") + fragment
}

// deliverySelectorName 是微信的档位选择参数名（[06 §6.5]）。
const deliverySelectorName = "x-snsvideoflag"

// alternativeURLs 收集**同一签名资产**的其他内存地址（[06 §8.2]）。
//
// 结果经 [CandidateSource.AlternativeURLs] 交给 service，再进
// `WechatContext.AlternativeURLs`（下载层还会按声明字节数与同资产条件再筛一遍）。
//
// 三个条件缺一不可：主机/端口/路径一致、`encfilekey` 与 `token` 一致且非空、
// 总量有上限。少了任何一条都可能把"另一条视频的地址"当成同资产的重试目标。
func alternativeURLs(base string, chosen wechat.MediaSecret, media []wechat.MediaSecret) []string {
	if strings.TrimSpace(chosen.EncfileKey) == "" || strings.TrimSpace(chosen.Token) == "" {
		// 共用路径下没有 encfilekey 就不构成身份（[06 §5.3]），此时不存在"同资产"。
		return nil
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return nil
	}
	chosenIdentity := strings.TrimSpace(chosen.URL) + chosen.URLToken

	seen := make(map[string]bool, 4)
	seen[base] = true
	collected := make([]string, 0, 4)

	consider := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] || len(collected) >= maxAlternativeURLs {
			return
		}
		parsed, parseErr := url.Parse(raw)
		if parseErr != nil || !sameWechatAsset(baseURL, parsed) {
			return
		}
		query := parsed.Query()
		if query.Get("encfilekey") != strings.TrimSpace(chosen.EncfileKey) {
			return
		}
		if query.Get("token") != strings.TrimSpace(chosen.Token) {
			return
		}
		seen[raw] = true
		collected = append(collected, raw)
	}

	for _, item := range media {
		identity := strings.TrimSpace(item.URL) + item.URLToken
		if identity == chosenIdentity {
			continue
		}
		consider(identity)
		for _, issued := range item.IssuedOriginalURLs {
			consider(issued)
		}
	}
	for _, issued := range chosen.IssuedOriginalURLs {
		consider(issued)
	}
	return collected
}

// sameWechatAsset 比较主机/端口与路径（[06 §8.2] 的第一条）。
func sameWechatAsset(base, candidate *url.URL) bool {
	if base == nil || candidate == nil {
		return false
	}
	if !strings.EqualFold(base.Scheme, candidate.Scheme) {
		return false
	}
	if !strings.EqualFold(base.Host, candidate.Host) {
		return false
	}
	return base.Path == candidate.Path
}

func copyHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	copied := make(map[string]string, len(headers))
	for key, value := range headers {
		copied[key] = value
	}
	return copied
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func firstPositive64(values ...int64) int64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}
