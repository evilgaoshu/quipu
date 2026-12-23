package memories_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
)

// Review signals are set by the server only.
func TestRESTCannotSetReviewSignals(t *testing.T) {
	v := newApprovalEnv(t, true, plainContent)
	for key, val := range map[string]any{
		"signals": 0, "conflict": []string{"x"}, "conflicts_with": []string{"x"},
		"ConflictsWith": []string{"x"}, "suggested_pinned": true, "SuggestedPinned": true,
	} {
		v.agent.Do("POST", "/v1/projects/"+v.proj.ID+"/memories",
			map[string]any{"content": "forged " + key, "kind": "fact", key: val}).
			WantError(http.StatusBadRequest, api.CodeInvalidJSON)
		v.agent.Do("PATCH", "/v1/memories/"+v.id, map[string]any{"content": "forged", key: val}).
			WantError(http.StatusBadRequest, api.CodeInvalidJSON)
	}
	var got map[string]any
	v.Must(json.Unmarshal(v.addReview().Proposed, &got))
	if want := (map[string]any{"signals": 1.0}); !reflect.DeepEqual(got, want) {
		t.Errorf("proposed = %v, want %v", got, want)
	}
}
