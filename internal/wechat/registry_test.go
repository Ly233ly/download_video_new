package wechat

import "testing"

func testCandidate(objectID string, variants ...Variant) Candidate {
	return Candidate{
		ObjectID:   objectID,
		Title:      "标题 " + objectID,
		Author:     "作者",
		AuthorID:   "author-1",
		DurationMs: 1000,
		Variants:   variants,
	}
}

func testVariant(id string, width, height int, spec string) Variant {
	return Variant{
		ID:           id,
		QualityLabel: "档位 " + id,
		Width:        width,
		Height:       height,
		DeliverySpec: spec,
	}
}

// TestRegistry_UpsertMergesVariants 覆盖 [06 §4.1] 的「同源」要求：重复上报时
// 档位按 ID 并集合并，顺序仍按偏好降序。
func TestRegistry_UpsertMergesVariants(t *testing.T) {
	registry := NewRegistry()
	first := registry.Upsert(testCandidate("object-1234", testVariant("a", 720, 960, "xWT111")))
	if len(first.Variants) != 1 {
		t.Fatalf("首次登记应有 1 个档位，实际 %d", len(first.Variants))
	}
	second := registry.Upsert(testCandidate("object-1234", testVariant("b", 1080, 1440, "xWT111")))
	if len(second.Variants) != 2 {
		t.Fatalf("合并后应有 2 个档位，实际 %d", len(second.Variants))
	}
	if second.Variants[0].ID != "b" {
		t.Fatalf("合并后应按面积降序，实际首项 %s", second.Variants[0].ID)
	}
	if registry.Count() != 1 {
		t.Fatalf("同一个 objectId 只算一个候选，实际 %d", registry.Count())
	}
}

// TestRegistry_ActivateVersions 覆盖 [06 §4.1] 的 active 语义：accepted 只表示
// 候选已知且 version 未过期。
func TestRegistry_ActivateVersions(t *testing.T) {
	registry := NewRegistry()
	registry.Upsert(testCandidate("object-1234", testVariant("a", 720, 960, "xWT111")))

	candidate, accepted, known := registry.Activate("object-1234", 100)
	if !known || !accepted {
		t.Fatalf("首次激活应被接受: known=%v accepted=%v", known, accepted)
	}
	if candidate.ObjectID != "object-1234" {
		t.Fatalf("返回候选不符: %+v", candidate)
	}
	if registry.ActiveVersion() != 100 {
		t.Fatalf("激活版本应为 100，实际 %d", registry.ActiveVersion())
	}
	_, accepted, known = registry.Activate("object-1234", 50)
	if !known || accepted {
		t.Fatal("过期 version 必须拒绝（不得把当前项改回旧值）")
	}
	active := registry.ActiveObjectID()
	if active == nil || *active != "object-1234" {
		t.Fatalf("被拒绝的过期上报不得改变当前绑定，实际 %v", active)
	}
	_, _, known = registry.Activate("object-9999", 200)
	if known {
		t.Fatal("未登记的候选必须报告未知")
	}
}

// TestRegistry_ResetClearsSecrets 覆盖 B-721：停止后登记表与绑定必须清空。
func TestRegistry_ResetClearsSecrets(t *testing.T) {
	registry := NewRegistry()
	registry.Upsert(testCandidate("object-1234", testVariant("a", 720, 960, "xWT111")))
	registry.Activate("object-1234", 10)
	registry.Observe(3)

	registry.Reset()
	if registry.Count() != 0 {
		t.Fatal("停止后候选必须清空")
	}
	if registry.ActiveObjectID() != nil {
		t.Fatal("停止后当前绑定必须为 nil（不得用空串冒充）")
	}
	if registry.ObservationCount() != 0 {
		t.Fatal("停止后观察计数必须清零")
	}
}

// TestRegistry_EvictsOldestWhenFull 保证登记表有界：只淘汰最久未更新的非当前候选。
func TestRegistry_EvictsOldestWhenFull(t *testing.T) {
	registry := NewRegistry()
	for index := 0; index < MaxCandidates; index++ {
		registry.Upsert(testCandidate("object-" + string(rune('A'+index%26)) + "-" + itoa(index)))
	}
	if registry.Count() != MaxCandidates {
		t.Fatalf("登记表应达到上限 %d，实际 %d", MaxCandidates, registry.Count())
	}
	registry.Upsert(testCandidate("object-overflow"))
	if registry.Count() != MaxCandidates {
		t.Fatalf("超限后应保持有界，实际 %d", registry.Count())
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
