package kg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGraphBuilderDeduplicatesAndFiltersDanglingEdges(t *testing.T) {
	b := newGraphBuilder()
	b.addNode(GraphExplorerNode{
		ID:         "person:1",
		Label:      "张三",
		Type:       "核心本人",
		Kind:       "person",
		Properties: map[string]string{"部门": "审计部", "空项": "   "},
	})
	b.addNode(GraphExplorerNode{
		ID:         "person:1",
		Label:      "不应覆盖",
		Type:       "协作者",
		Kind:       "person",
		Properties: map[string]string{"岗位": "主办"},
	})
	b.addNode(GraphExplorerNode{ID: "dept:10", Label: "审计部", Type: "组织部门", Kind: "dept"})

	b.addEdge("person:1", "dept:10", "所属部门", 1, nil)
	b.addEdge("person:1", "dept:10", "所属部门", 1, nil) // duplicate ignored
	b.addEdge("person:1", "dept:999", "悬空边", 1, nil) // missing target ignored

	if len(b.nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(b.nodes))
	}
	if b.nodes[0].Type != "核心本人" || b.nodes[0].Properties["岗位"] != "主办" {
		t.Fatalf("unexpected merged node: %+v", b.nodes[0])
	}
	if _, ok := b.nodes[0].Properties["空项"]; ok {
		t.Fatalf("blank property should be stripped: %+v", b.nodes[0].Properties)
	}
	if len(b.edges) != 1 {
		t.Fatalf("expected 1 deduplicated valid edge, got %d", len(b.edges))
	}
}

func TestBuildSchemaGraphExplorerReturnsSixNodesAndTenEdges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Statement string `json:"statement"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		val := 12
		if strings.Contains(body.Statement, ":Person") {
			val = 3388
		} else if strings.Contains(body.Statement, ":Episode") {
			val = 34264
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"fields": []string{"c"},
				"values": [][]any{{val}},
			},
		})
	}))
	defer srv.Close()

	client := newRelateClient(srv.URL, "", "")
	resp, err := buildGraphExplorer(context.Background(), client, nil, "100", GraphExplorerReq{View: "schema"})
	if err != nil {
		t.Fatalf("buildGraphExplorer(schema) failed: %v", err)
	}
	if resp.View != "schema" || len(resp.Nodes) != 6 || len(resp.Edges) != 10 {
		t.Fatalf("unexpected schema graph: view=%s nodes=%d edges=%d", resp.View, len(resp.Nodes), len(resp.Edges))
	}
	if resp.TotalStoreNodes < 3388+34264 {
		t.Fatalf("expected aggregated node totals, got %d", resp.TotalStoreNodes)
	}
}

func TestBuildSchemaGraphExplorerReturnsErrorOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "db restarting", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := newRelateClient(srv.URL, "", "")
	if _, err := buildGraphExplorer(context.Background(), client, nil, "100", GraphExplorerReq{View: "schema"}); err == nil {
		t.Fatalf("expected error when RelateDB returns HTTP 503, got nil")
	}
}

func TestBuildEgoEcosystemGraphPrunesDetachedOrgGroupsAndKeepsConnectedEntities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Statement string `json:"statement"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		stmt := body.Statement
		writeResp := func(fields []string, values [][]any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"fields": fields, "values": values},
			})
		}

		switch {
		case strings.Contains(stmt, "RETURN count("):
			writeResp([]string{"c"}, [][]any{{10}})
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})"):
			writeResp([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"100", "彭志", "审计管理处", "审计部", "主办"}})
		case strings.Contains(stmt, "MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)"):
			writeResp([]string{"uid", "name", "dept", "l2", "job", "shared_eps"}, [][]any{{"200", "李琼", "审计三处", "审计部", "处长", 18}})
		case strings.Contains(stmt, "MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)"):
			writeResp([]string{"cid", "title", "ep_cnt"}, [][]any{{"g1", "数智化审计工作组", 42}})
		case strings.Contains(stmt, "MATCH (e:Episode)-[:IN_CONVERSATION]->(c:Conversation)"):
			// Return an unrelated org-wide group with zero connecting edges -> must be pruned.
			writeResp([]string{"cid", "title", "ep_cnt"}, [][]any{{"g_orphan", "无关大群", 99}})
		default:
			writeResp([]string{}, [][]any{})
		}
	}))
	defer srv.Close()

	client := newRelateClient(srv.URL, "", "")
	resp, err := buildGraphExplorer(context.Background(), client, nil, "100", GraphExplorerReq{View: "ego"})
	if err != nil {
		t.Fatalf("buildGraphExplorer(ego) failed: %v", err)
	}
	seen := make(map[string]bool, len(resp.Nodes))
	for _, n := range resp.Nodes {
		seen[n.ID] = true
	}
	if !seen["person:100"] || !seen["person:200"] || !seen["conv:g1"] {
		t.Fatalf("expected self, peer, and ego group nodes, got %+v", seen)
	}
	if seen["conv:g_orphan"] {
		t.Fatalf("detached org-wide group conv:g_orphan should have been pruned")
	}
}

func TestExpandNodeNeighborsHandlesAllFourEntityKinds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Statement string `json:"statement"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		stmt := body.Statement
		writeResp := func(fields []string, values [][]any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"fields": fields, "values": values},
			})
		}

		switch {
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})\n"):
			writeResp([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长"}})
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})-[:IN_DEPT]->(d:Department)"):
			writeResp([]string{"did", "name", "l2", "path"}, [][]any{{"d1", "审计部", "审计部", "/三峡/审计部"}})
		case strings.Contains(stmt, "MATCH (d:Department {dept_id: $did})\n"):
			writeResp([]string{"name", "l2", "path"}, [][]any{{"审计部", "审计部", "/三峡/审计部"}})
		case strings.Contains(stmt, "MATCH (p:Person)-[:IN_DEPT]->(d:Department {dept_id: $did})"):
			writeResp([]string{"uid", "name", "dept", "l2", "job", "cnt"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长", 12}})
		case strings.Contains(stmt, "MATCH (c:Conversation {conv_id: $cid})\n"):
			writeResp([]string{"title"}, [][]any{{"数智化审计工作组"}})
		case strings.Contains(stmt, "MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})"):
			writeResp([]string{"uid", "name", "dept", "l2", "job", "cnt"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长", 9}})
		case strings.Contains(stmt, "MATCH (a:Asset {asset_id: $aid})\n"):
			writeResp([]string{"fname", "ext", "local_path", "msg_lid"}, [][]any{{"验收方案.docx", "docx", "", "m1"}})
		case strings.Contains(stmt, "MATCH (p:Person)-[:SENT_ASSET]->(a:Asset {asset_id: $aid})"):
			writeResp([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长"}})
		default:
			writeResp([]string{}, [][]any{})
		}
	}))
	defer srv.Close()

	client := newRelateClient(srv.URL, "", "")
	for _, tc := range []struct {
		focus       string
		wantNeighbor string
	}{
		{"person:200", "dept:d1"},
		{"dept:d1", "person:200"},
		{"conv:g1", "person:200"},
		{"asset:a1", "person:200"},
	} {
		resp, err := buildGraphExplorer(context.Background(), client, nil, "100", GraphExplorerReq{
			View:        "ego",
			FocusNodeID: tc.focus,
			Limit:       1, // verifies limit/2 clamping does not send LIMIT 0
		})
		if err != nil {
			t.Fatalf("expand %s failed: %v", tc.focus, err)
		}
		found := false
		for _, n := range resp.Nodes {
			if n.ID == tc.wantNeighbor {
				found = true
				break
			}
		}
		if !found || len(resp.Edges) == 0 {
			t.Fatalf("expand %s missing neighbor %s or edges: nodes=%+v edges=%+v", tc.focus, tc.wantNeighbor, resp.Nodes, resp.Edges)
		}
	}
}
