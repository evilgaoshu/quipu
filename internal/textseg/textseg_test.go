package textseg

import (
	"strings"
	"testing"
)

func TestSegmentForFTS(t *testing.T) {
	cases := map[string]string{
		"":                               "",
		"Database migrations on MySQL 8": "Database migrations on MySQL 8",
		"提交信息":                           "提交 交信 信息",
		"用":                              "用",
		"用pnpm管理依赖":                      "用 pnpm 管理 理依 依赖",
		"提交信息用中文，不要在本机跑重任务。": "提交 交信 信息 息用 用中 中文 ， 不要 要在 在本 本机 机跑 跑重 重任 任务 。",
		"API 用 gRPC":              "API 用 gRPC",
		"ひらがなとカタカナ":               "ひら らが がな なと とカ カタ タカ カナ",
		"한국어":                     "한국 국어",
		"line one\n第二行":           "line one\n 第二 二行",
		"snake_case 与 kebab-case": "snake_case 与 kebab-case",
	}
	for in, want := range cases {
		if got := SegmentForFTS(in); got != want {
			t.Errorf("SegmentForFTS(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestMatchQuery(t *testing.T) {
	cases := map[string]string{
		"":                    "",
		"   ，。!?":             "",
		"mysql":               `"mysql"`,
		"MySQL 8":             `"MySQL" AND "8"`,
		"跑重任务":                `"跑重" AND "重任" AND "任务"`,
		"用 pnpm":              `"用" AND "pnpm"`,
		`foo" OR bar NEAR(x)`: `"foo" AND "OR" AND "bar" AND "NEAR" AND "x"`,
		"Go go GO":            `"Go"`,
		"kebab-case":          `"kebab" AND "case"`,
	}
	for in, want := range cases {
		if got := MatchQuery(in); got != want {
			t.Errorf("MatchQuery(%q) = %q, want %q", in, got, want)
		}
	}
	// Operators in user input never reach FTS5 unquoted.
	for _, q := range []string{`a* OR b`, `"unbalanced`, `col:value`, `^start`} {
		for _, part := range strings.Split(MatchQuery(q), " AND ") {
			if !strings.HasPrefix(part, `"`) || !strings.HasSuffix(part, `"`) {
				t.Errorf("MatchQuery(%q) has unquoted term %q", q, part)
			}
		}
	}
}

func TestIndexTokens(t *testing.T) {
	got := IndexTokens("Go go GO 数据库")
	want := []string{"go", "go", "go", "数据", "据库"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("IndexTokens = %v, want %v", got, want)
	}
	if got := IndexTokens("  !?。  "); len(got) != 0 {
		t.Errorf("punctuation only: %v", got)
	}
}

func TestQueryTermsAndCap(t *testing.T) {
	got := QueryTerms("how do I fix the SQLite database lock in tests?")
	for _, stop := range []string{"how", "do", "I", "the", "in"} {
		for _, term := range got {
			if strings.EqualFold(term, stop) {
				t.Errorf("stopword %q leaked into QueryTerms: %v", stop, got)
			}
		}
	}
	// CJK particles are stripped as boundaries before bigramming.
	zh := QueryTerms("用户的手机号怎么查吗")
	for _, bad := range []string{"户的", "的手", "怎么", "查吗"} {
		for _, term := range zh {
			if term == bad {
				t.Errorf("noise bigram %q leaked into QueryTerms: %v", bad, zh)
			}
		}
	}
	// All-stopword query falls back to Terms(query) instead of returning empty.
	if fb := QueryTerms("is it not the"); len(fb) == 0 {
		t.Error("all-stopword query returned empty")
	}
	// All-particle CJK query (> MaxQueryTerms unique bigrams) also applies the cap.
	particles := []rune{'的', '了', '吗', '呢', '吧', '啊', '呀', '啦'}
	var particleSeq strings.Builder
	for _, a := range particles {
		for _, b := range particles {
			particleSeq.WriteRune(a)
			particleSeq.WriteRune(b)
			particleSeq.WriteByte(' ')
		}
	}
	if len(Terms(particleSeq.String())) <= MaxQueryTerms {
		t.Fatalf("test setup error: expected > %d particle bigrams", MaxQueryTerms)
	}
	if cappedParticles := QueryTerms(particleSeq.String()); len(cappedParticles) != MaxQueryTerms {
		t.Errorf("all-particle fallback len = %d, want %d", len(cappedParticles), MaxQueryTerms)
	}
	// Long prompt (> MaxQueryTerms) is capped while preserving identifiers at the end.
	var words []string
	for i := 0; i < 60; i++ {
		words = append(words, "word"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26)))
	}
	words = append(words, "ERR_WAL_CHECKPOINT_LOCKED", "SetMaxOpenConns", "E4096")
	capped := QueryTerms(strings.Join(words, " "))
	if len(capped) != MaxQueryTerms {
		t.Fatalf("len(capped) = %d, want %d", len(capped), MaxQueryTerms)
	}
	joined := strings.Join(capped, " ")
	for _, id := range []string{"SetMaxOpenConns", "E4096", "CHECKPOINT"} {
		if !strings.Contains(joined, id) {
			t.Errorf("capped terms dropped identifier %q: %v", id, capped)
		}
	}
}

func TestIsIdentToken(t *testing.T) {
	yes := []string{"ECONNREFUSED", "SIGTERM", "SetMaxOpenConns", "IDCard", "parseHeaderFrameV3", "E4096", "v2", "04c", "sha256"}
	for _, tok := range yes {
		if !IsIdentToken(tok) {
			t.Errorf("IsIdentToken(%q) = false, want true", tok)
		}
	}
	no := []string{"", "HTTP", "API", "SQL", "UI", "database", "Locked", "数据", "12345"}
	for _, tok := range no {
		if IsIdentToken(tok) {
			t.Errorf("IsIdentToken(%q) = true, want false", tok)
		}
	}
}

func TestCompoundPhrases(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"check client_max_body_size and mask.IDCard", []string{"client max body size", "mask IDCard"}},
		{"排查E_OUTBOX_POISON_BATCH怎么处理", []string{"E OUTBOX POISON BATCH"}},
		{"检查internal/store/store.go里的问题", []string{"internal store store go"}},
		{"use --force-with-lease on ALM-7714", []string{"force with lease", "ALM 7714"}},
		{"plain words and e.g. tiny", nil},
	}
	for _, c := range cases {
		got := CompoundPhrases(c.in)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("CompoundPhrases(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestMatchAnyQuery(t *testing.T) {
	if got := MatchAnyQuery("  ，。!? "); got != "" {
		t.Errorf("empty/punct = %q", got)
	}
	got := MatchAnyQuery("what is client_max_body_size in nginx")
	if !strings.Contains(got, `"client max body size"`) || !strings.Contains(got, `"nginx"`) {
		t.Errorf("MatchAnyQuery = %q", got)
	}
	if strings.Contains(got, `"what"`) || strings.Contains(got, `"is"`) || strings.Contains(got, `"in"`) {
		t.Errorf("stopwords leaked into MatchAnyQuery: %q", got)
	}
	// Operators in user input never reach FTS5 unquoted.
	for _, q := range []string{`a* OR b`, `"unbalanced`, `col:value`, `^start`, `NEAR(a b) NOT c`} {
		expr := MatchAnyQuery(q)
		if expr == "" {
			t.Errorf("MatchAnyQuery(%q) unexpectedly empty", q)
			continue
		}
		for _, part := range strings.Split(expr, " OR ") {
			if !strings.HasPrefix(part, `"`) || !strings.HasSuffix(part, `"`) {
				t.Errorf("MatchAnyQuery(%q) has unquoted term %q", q, part)
			}
		}
	}
}
