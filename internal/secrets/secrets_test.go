package secrets

import (
	"reflect"
	"strings"
	"testing"
)

// Test values are assembled from pieces so that no complete credential-
// looking literal appears in the source (and they are obviously fake).
func fake(parts ...string) string { return strings.Join(parts, "") }

var (
	fakeOpenAI    = fake("sk-", "proj-", "FAKEfake0123456789abcdefFAKE")
	fakeOpenAIOld = fake("sk", "-", "abcdefghijklmnopqrstuvwxyz012345")
	fakeAnthropic = fake("sk-", "ant-", "api03-", "FAKEfakeFAKEfake0123456789")
	fakeGitHub    = fake("ghp", "_", strings.Repeat("A1b2", 9))
	fakeGitHubPAT = fake("github", "_pat_", "11FAKE0123456789abcdef_ghijklmnopqrstu")
	fakeAWSAK     = fake("AKIA", "FAKE", "EXAMPLE12345")
	fakeAWSSK     = fake("wJalrXUtnFEMI", "/K7MDENG/", "bPxRfiCYFAKEKEY123")
	fakeGoogle    = fake("AIza", "SyFAKE", "-fake_0123456789abcdefghijklm")
	fakeSlack     = fake("xox", "b-", "123456789012-FAKEfakeFAKE")
	fakeStripe    = fake("sk_", "live_", "FAKEfake0123456789ab")
	fakeJWT       = fake("eyJ", "hbGciOiJIUzI1NiJ9", ".eyJ", "zdWIiOiJmYWtlIn0", ".", "c2lnbmF0dXJlZmFrZQ")
	fakeQuipu     = fake("qp_", "FAKEfake0123456789FAKEfake0123456789abc")
	fakeRandom    = fake("Zx8Qp2Lm", "Wv9Rt4Ky", "Hn6Bc3Df", "Gj7Ms5Ta")
	fakePEM       = fake("-----BEGIN ", "RSA PRIVATE KEY-----\n", "MIIEpAIBAAKCAQEAfakefakefakefakefakefake\n", "-----END RSA ", "PRIVATE KEY-----")
)

func TestRedactDetects(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // expected output
		typ  string
	}{
		{"openai project key", "export OPENAI_API_KEY=" + fakeOpenAI, "export OPENAI_API_KEY=[REDACTED:openai_key]", "openai_key"},
		{"openai legacy key", "key " + fakeOpenAIOld + " works", "key [REDACTED:openai_key] works", "openai_key"},
		{"anthropic key", "use " + fakeAnthropic, "use [REDACTED:anthropic_key]", "anthropic_key"},
		{"github token", "GH token " + fakeGitHub + ".", "GH token [REDACTED:github_token].", "github_token"},
		{"github fine-grained pat", fakeGitHubPAT, "[REDACTED:github_token]", "github_token"},
		{"aws access key", "id=" + fakeAWSAK, "id=[REDACTED:aws_access_key]", "aws_access_key"},
		{"aws secret key", "aws_secret_access_key = " + fakeAWSSK, "aws_secret_access_key = [REDACTED:aws_secret_key]", "aws_secret_key"},
		{"google api key", "maps key " + fakeGoogle, "maps key [REDACTED:google_api_key]", "google_api_key"},
		{"slack token", "SLACK " + fakeSlack, "SLACK [REDACTED:slack_token]", "slack_token"},
		{"stripe key", "stripe: " + fakeStripe, "stripe: [REDACTED:stripe_key]", "stripe_key"},
		{"jwt", "Cookie: session=" + fakeJWT, "Cookie: session=[REDACTED:jwt]", "jwt"},
		{"quipu key", "QUIPU " + fakeQuipu, "QUIPU [REDACTED:quipu_api_key]", "quipu_api_key"},
		{"pem block", "key:\n" + fakePEM + "\nend", "key:\n[REDACTED:private_key]\nend", "private_key"},
		{"truncated pem", fake("-----BEGIN ", "PRIVATE KEY-----\n", "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n"), "[REDACTED:private_key]\n", "private_key"},
		{"url basic auth", "postgres://app:hunter2pass@db.internal:5432/app", "postgres://app:[REDACTED:url_password]@db.internal:5432/app", "url_password"},
		{"password assignment quoted", `db.password = "hunter2"`, `db.password = "[REDACTED:password_assignment]"`, "password_assignment"},
		{"json password", `{"password": "correct horse"}`, `{"password": "[REDACTED:password_assignment]"}`, "password_assignment"},
		{"env style", "DB_PASSWORD=hunter", "DB_PASSWORD=[REDACTED:password_assignment]", "password_assignment"},
		{"token colon", "token: abc123def456", "token: [REDACTED:password_assignment]", "password_assignment"},
		{"client secret yaml", "client_secret: 9f8e7d6c5b4a", "client_secret: [REDACTED:password_assignment]", "password_assignment"},
		{"cli flag", "mysql --password s3cr3t! -h db", "mysql --password [REDACTED:password_flag] -h db", "password_flag"},
		{"bearer header", "Authorization: Bearer abcdefABCDEF0123456789xyz", "Authorization: Bearer [REDACTED:bearer_token]", "bearer_token"},
		{"high entropy", "seed " + fakeRandom + " end", "seed [REDACTED:high_entropy] end", "high_entropy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, types := Redact(c.in)
			if got != c.want {
				t.Errorf("Redact(%q)\n got  %q\n want %q", c.in, got, c.want)
			}
			found := false
			for _, ty := range types {
				if ty == c.typ {
					found = true
				}
			}
			if !found {
				t.Errorf("types = %v, want %s", types, c.typ)
			}
			// Idempotent: redacting again changes nothing.
			again, types2 := Redact(got)
			if again != got || len(types2) != 0 {
				t.Errorf("second pass changed %q -> %q (%v)", got, again, types2)
			}
		})
	}
}

func TestNoFalsePositives(t *testing.T) {
	clean := []string{
		"Run `make test` before committing; CI uses Go 1.25.",
		"git sha 3f1c2a9b8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a fixed it",
		"sha256: 9b74c9897bac770ffc029102a200c5de9b74c9897bac770ffc029102a200c5de",
		"request id 550e8400-e29b-41d4-a716-446655440000 failed",
		"memory 01JD8X5Q9W2R7T3Y6U4I8O0P1A was updated",
		"files live in internal/store/migrations/0001_identity.sql and web/src/components/MemoryList.tsx",
		"import github.com/modelcontextprotocol/go-sdk/mcp",
		"func getUserProfileByIdentifierAndTimestamp2(ctx context.Context)",
		"type Login struct { Password string `json:\"password\"` }",
		"password: string;",
		"token := r.Header.Get(\"Authorization\")",
		"Password: cfg.Database.Password,",
		"set the token via QUIPU_API_KEY=${QUIPU_API_KEY}",
		"api_key = os.getenv(\"OPENAI_API_KEY\")",
		"password=<your password>",
		"the token: expired yesterday",
		"secret: ****",
		"Credentials live in 1Password; never paste them.",
		"Ask for a task-level breakdown: task-" + "abcdefghijklmnopqrstuvwxyz is fine",
		"https://github.com/evilgaoshu/quipu/blob/main/docs/design.md",
		"https://user@example.com/path",
		"迁移必须在 MySQL 8 上验证，因为 SQLite 会掩盖语法问题。",
		"data:image/png;base64,iVBORw0K",
		"ThisIsAPlainSentenceWrittenInCamelCaseWithoutDigits",
		"Use [REDACTED:openai_key] as before",
	}
	for _, s := range clean {
		if got, types := Redact(s); got != s || types != nil {
			t.Errorf("false positive:\n in  %q\n out %q (%v)", s, got, types)
		}
	}
}

func TestRedactMultipleAndTypes(t *testing.T) {
	in := "a " + fakeAWSAK + " b " + fakeGitHub + " c " + fakeAWSAK
	got, types := Redact(in)
	if want := "a [REDACTED:aws_access_key] b [REDACTED:github_token] c [REDACTED:aws_access_key]"; got != want {
		t.Fatalf("got %q", got)
	}
	if !reflect.DeepEqual(types, []string{"aws_access_key", "github_token"}) {
		t.Fatalf("types %v", types)
	}
	if !reflect.DeepEqual(Markers(got), types) {
		t.Fatalf("Markers %v", Markers(got))
	}
	a, b := "x "+fakeSlack, "y"
	all := RedactAll(&a, &b, nil)
	if a != "x [REDACTED:slack_token]" || b != "y" || !reflect.DeepEqual(all, []string{"slack_token"}) {
		t.Fatalf("RedactAll: %q %q %v", a, b, all)
	}
	if !Contains(fakeStripe) || Contains("hello") {
		t.Fatal("Contains")
	}
}

func TestShannon(t *testing.T) {
	if h := shannon("aaaa"); h != 0 {
		t.Fatalf("entropy of aaaa = %v", h)
	}
	if h := shannon("abcd"); h != 2 {
		t.Fatalf("entropy of abcd = %v", h)
	}
}
