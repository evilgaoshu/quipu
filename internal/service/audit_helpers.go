package service

import (
	"encoding/json"
	"sort"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// auditReasonLimit bounds reasons copied into audit entries.
const auditReasonLimit = 200

// auditReason trims a reason for the audit log.
func auditReason(r string) string { return domain.TruncateRunes(r, auditReasonLimit) }

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// memoryDiff summarises what changed between two states of a memory for the
// audit log. Content is never recorded, only its hash and length; other
// fields are recorded as [before, after].
func memoryDiff(prev, cur *domain.Memory) map[string]any {
	d := map[string]any{"content_hash": cur.ContentHash}
	if prev.ContentHash != cur.ContentHash {
		d["content_hash"] = []string{prev.ContentHash, cur.ContentHash}
		d["content_len"] = []int{len([]rune(prev.Content)), len([]rune(cur.Content))}
	}
	pair := func(name string, a, b string) {
		if a != b {
			d[name] = []string{a, b}
		}
	}
	pair("kind", string(prev.Kind), string(cur.Kind))
	pair("mode", string(prev.Mode), string(cur.Mode))
	pair("status", string(prev.Status), string(cur.Status))
	pair("trust", string(prev.Trust), string(cur.Trust))
	if !sameJSON(prev.Scope, cur.Scope) {
		d["scope_changed"] = true
	}
	if !sameJSON(prev.ExpiresAt, cur.ExpiresAt) {
		d["expires_at_changed"] = true
	}
	return d
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// settingsDiff returns the settings fields that differ, as [before, after].
func settingsDiff(before, after ProjectSettingsView) map[string]any {
	var b, a map[string]any
	bb, _ := json.Marshal(before)
	ab, _ := json.Marshal(after)
	_ = json.Unmarshal(bb, &b)
	_ = json.Unmarshal(ab, &a)
	out := map[string]any{}
	for k, v := range a {
		if !sameJSON(b[k], v) {
			out[k] = []any{b[k], v}
		}
	}
	return out
}
