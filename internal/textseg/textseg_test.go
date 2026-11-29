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
