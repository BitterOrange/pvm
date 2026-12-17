package daemon

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestExitAndRuleGroupsNamespaceAndNesting(t *testing.T) {
	home := t.TempDir()
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Ensure(cluster.DefaultClusterID); err != nil {
		t.Fatal(err)
	}
	exitsDir := filepath.Join(home, "exits")
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(exitsDir, &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(p, nil, nil, "", cs)
	mux := srv.handler()

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Create exit group us-pool.
	if rec := do("PUT", "/v1/exit-groups/us-pool", map[string]any{"members": []string{"exit1", "exit2"}}); rec.Code != 200 {
		t.Fatalf("PUT exit-group us-pool = %d: %s", rec.Code, rec.Body.String())
	}
	// Namespace collision: cannot create rule group with same name as exit or exit group.
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "us-pool"}); rec.Code == 201 {
		t.Fatalf("rule group collided with exit group: %s", rec.Body.String())
	}
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "exit1"}); rec.Code == 201 {
		t.Fatalf("rule group collided with exit: %s", rec.Body.String())
	}
	// Create two rule groups.
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "work-rules"}); rec.Code != 201 {
		t.Fatalf("POST route-groups work-rules = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "other-rules"}); rec.Code != 201 {
		t.Fatalf("POST route-groups other-rules = %d: %s", rec.Code, rec.Body.String())
	}
	// Cannot create exit group colliding with rule group.
	if rec := do("PUT", "/v1/exit-groups/work-rules", map[string]any{"members": []string{"exit1"}}); rec.Code == 200 {
		t.Fatalf("exit group collided with rule group: %s", rec.Body.String())
	}
	// Rule group can route to exit group us-pool, and cannot nest other-rules.
	if err := srv.checkRuleExit("us-pool"); err != nil {
		t.Fatalf("checkRuleExit(us-pool): %v", err)
	}
	if err := srv.checkRuleExit("other-rules"); err == nil {
		t.Fatal("nested rule group should be rejected")
	}
	// regionExit returns primary member for exit group and "" for rule group.
	if got := srv.regionExit("us-pool"); got != "exit1" {
		t.Fatalf("regionExit(us-pool) = %q, want exit1", got)
	}
	if got := srv.regionExit("work-rules"); got != "" {
		t.Fatalf("regionExit(work-rules) = %q, want empty", got)
	}
	// gatewayConfigFromCluster expands us-pool members into Exits and ExitGroups.
	cl := cs.Get(cluster.DefaultClusterID)
	cl.DefaultExit = "us-pool"
	raw := gatewayConfigFromCluster(srv, cl)
	var doc struct {
		Exits      map[string]any      `json:"exits"`
		ExitGroups map[string][]string `json:"exit_groups"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Exits) != 2 || len(doc.ExitGroups["us-pool"]) != 2 {
		t.Fatalf("gateway config did not expand exit group: %s", string(raw))
	}
}
