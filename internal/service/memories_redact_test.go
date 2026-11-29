package service

import (
	"reflect"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestWritesRedactSecrets(t *testing.T) {
	e := newEnv(t)
	ag := e.agent(e.alice, "bot", domain.PermRead|domain.PermWrite|domain.PermUpdate, e.proj)
	key := "AKIA" + "FAKEEXAMPLE12345"
	res, err := e.svc.Memories.Create(e.ctx, ag, CreateMemoryInput{ProjectID: e.proj.ID, Kind: domain.KindFact,
		Content: "S3 uploads use access key " + key + ".", Source: domain.Source{Excerpt: "password = \"hunter22\""}})
	e.must(err)
	m := res.Memory
	if strings.Contains(m.Content, key) || strings.Contains(m.Source.Excerpt, "hunter22") {
		t.Fatalf("stored secrets: %q / %q", m.Content, m.Source.Excerpt)
	}
	want := []string{"aws_access_key", "password_assignment"}
	if !reflect.DeepEqual(res.Redacted, want) || !reflect.DeepEqual(m.Redactions, want) {
		t.Fatalf("redacted %v, memory %v", res.Redacted, m.Redactions)
	}
	got, err := e.svc.Memories.Get(e.ctx, e.alice, m.ID)
	e.must(err)
	if !reflect.DeepEqual(got.Redactions, want) {
		t.Fatalf("reloaded redactions %v", got.Redactions)
	}
	// Duplicate detection compares the redacted form.
	dup, err := e.svc.Memories.FindDuplicate(e.ctx, ag, e.proj.ID, "S3 uploads use access key "+key+".")
	e.must(err)
	if dup == nil || dup.ID != m.ID {
		t.Fatal("duplicate with a secret not found")
	}
	c := "Token is ghp_" + strings.Repeat("Zz9y", 9)
	up, err := e.svc.Memories.Update(e.ctx, ag, m.ID, UpdateMemoryInput{Content: &c, Reason: "x"})
	e.must(err)
	if strings.Contains(up.Memory.Content, "ghp_") || !reflect.DeepEqual(up.Redacted, []string{"github_token"}) {
		t.Fatalf("update: %q %v", up.Memory.Content, up.Redacted)
	}
	// Proposals (extraction) are redacted too and never applied.
	pr, err := e.svc.Memories.Propose(e.ctx, ag, m.ID, ProposeInput{Op: "update", Content: "key " + key, Reason: "r"})
	e.must(err)
	if pr.Review == nil || strings.Contains(string(pr.Review.Proposed), key) || pr.Memory.Version != up.Memory.Version {
		t.Fatalf("propose: %+v %s", pr, pr.Review.Proposed)
	}
}
