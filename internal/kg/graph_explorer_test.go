package kg

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type funcQueryer func(ctx context.Context, statement string, params map[string]any) (*queryResult, error)

func (f funcQueryer) Query(ctx context.Context, statement string, params map[string]any) (*queryResult, error) {
	return f(ctx, statement, params)
}

func (f funcQueryer) Checkpoint(context.Context) error { return nil }

func makeRows(fields []string, values [][]any) *queryResult {
	rows := make([]map[string]any, 0, len(values))
	for _, vals := range values {
		row := make(map[string]any, len(fields))
		for i, k := range fields {
			if i < len(vals) {
				row[k] = vals[i]
			}
		}
		rows = append(rows, row)
	}
	return &queryResult{Fields: fields, Rows: rows}
}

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
	client := funcQueryer(func(_ context.Context, stmt string, _ map[string]any) (*queryResult, error) {
		val := 12
		if strings.Contains(stmt, ":Person") {
			val = 3388
		} else if strings.Contains(stmt, ":Episode") {
			val = 34264
		}
		return makeRows([]string{"c"}, [][]any{{val}}), nil
	})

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
	client := funcQueryer(func(_ context.Context, _ string, _ map[string]any) (*queryResult, error) {
		return nil, errors.New("db restarting")
	})
	if _, err := buildGraphExplorer(context.Background(), client, nil, "100", GraphExplorerReq{View: "schema"}); err == nil {
		t.Fatalf("expected error when graphQueryer fails, got nil")
	}
}

func TestBuildEgoEcosystemGraphPrunesDetachedOrgGroupsAndKeepsConnectedEntities(t *testing.T) {
	client := funcQueryer(func(_ context.Context, stmt string, _ map[string]any) (*queryResult, error) {
		switch {
		case strings.Contains(stmt, "RETURN count("):
			return makeRows([]string{"c"}, [][]any{{10}}), nil
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"100", "彭志", "审计管理处", "审计部", "主办"}}), nil
		case strings.Contains(stmt, "MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job", "shared_eps"}, [][]any{{"200", "李琼", "审计三处", "审计部", "处长", 18}}), nil
		case strings.Contains(stmt, "MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)"):
			return makeRows([]string{"cid", "title", "ep_cnt"}, [][]any{{"g1", "数智化审计工作组", 42}}), nil
		case strings.Contains(stmt, "MATCH (e:Episode)-[:IN_CONVERSATION]->(c:Conversation)"):
			return makeRows([]string{"cid", "title", "ep_cnt"}, [][]any{{"g_orphan", "无关大群", 99}}), nil
		default:
			return makeRows(nil, nil), nil
		}
	})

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
	client := funcQueryer(func(_ context.Context, stmt string, _ map[string]any) (*queryResult, error) {
		switch {
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})\n"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长"}}), nil
		case strings.Contains(stmt, "MATCH (p:Person {uid: $uid})-[:IN_DEPT]->(d:Department)"):
			return makeRows([]string{"did", "name", "l2", "path"}, [][]any{{"d1", "审计部", "审计部", "/三峡/审计部"}}), nil
		case strings.Contains(stmt, "MATCH (d:Department {dept_id: $did})\n"):
			return makeRows([]string{"name", "l2", "path"}, [][]any{{"审计部", "审计部", "/三峡/审计部"}}), nil
		case strings.Contains(stmt, "MATCH (p:Person)-[:IN_DEPT]->(d:Department {dept_id: $did})"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job", "cnt"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长", 12}}), nil
		case strings.Contains(stmt, "MATCH (c:Conversation {conv_id: $cid})\n"):
			return makeRows([]string{"title"}, [][]any{{"数智化审计工作组"}}), nil
		case strings.Contains(stmt, "MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job", "cnt"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长", 9}}), nil
		case strings.Contains(stmt, "MATCH (a:Asset {asset_id: $aid})\n"):
			return makeRows([]string{"fname", "ext", "local_path", "msg_lid"}, [][]any{{"验收方案.docx", "docx", "", "m1"}}), nil
		case strings.Contains(stmt, "MATCH (p:Person)-[:SENT_ASSET]->(a:Asset {asset_id: $aid})"):
			return makeRows([]string{"uid", "name", "dept", "l2", "job"}, [][]any{{"200", "李琼", "审计部", "审计部", "处长"}}), nil
		default:
			return makeRows(nil, nil), nil
		}
	})

	for _, tc := range []struct {
		focus        string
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
			Limit:       1,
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

func TestBuildGraphEdgeDetailPersonPairAndPersonConv(t *testing.T) {
	client := funcQueryer(func(_ context.Context, stmt string, _ map[string]any) (*queryResult, error) {
		switch {
		case strings.Contains(stmt, "count(DISTINCT e) AS ep_cnt") && strings.Contains(stmt, "uid: $a"):
			return makeRows(
				[]string{"cid", "title", "cat", "ep_cnt", "last_ts"},
				[][]any{
					{"g_100", "数智化审计工作组", "group", 42, 1760500000},
					{"dm_200", "梁中", "dm", 18, 1760600000},
				},
			), nil
		case strings.Contains(stmt, "RETURN e.ep_id AS ep_id, c.conv_id AS cid"):
			return makeRows(
				[]string{"ep_id", "cid", "msg_lid", "start_ts", "msg_cnt", "snippet"},
				[][]any{
					{"ep_dm_1", "dm_200", "9001", 1760600000, 6, "二期验收材料我发你了"},
					{"ep_g_1", "g_100", "8801", 1760500000, 12, "请大家核对第14页联调截图"},
				},
			), nil
		case strings.Contains(stmt, "-[r:MENTIONED]-"):
			return makeRows([]string{"cnt"}, [][]any{{7}}), nil
		case strings.Contains(stmt, "-[r:REPLIED_TO]-"):
			return makeRows([]string{"cnt"}, [][]any{{4}}), nil
		case strings.Contains(stmt, "count(DISTINCT e) AS ep_cnt") && strings.Contains(stmt, "conv_id: $cid"):
			return makeRows([]string{"title", "cat", "ep_cnt", "last_ts"}, [][]any{{"数智化审计工作组", "group", 42, 1760500000}}), nil
		case strings.Contains(stmt, "RETURN e.ep_id AS ep_id, COALESCE(e.first_msg_lid"):
			return makeRows([]string{"ep_id", "msg_lid", "start_ts", "msg_cnt", "snippet"}, [][]any{
				{"ep_g_1", "8801", 1760500000, 12, "请大家核对第14页联调截图"},
			}), nil
		default:
			return makeRows(nil, nil), nil
		}
	})

	res, err := buildGraphEdgeDetail(context.Background(), client, nil, GraphEdgeDetailReq{
		SourceID: "person:100",
		TargetID: "person:200",
		Limit:    20,
	})
	if err != nil {
		t.Fatalf("buildGraphEdgeDetail(person-person) failed: %v", err)
	}
	if res.TotalConversations != 2 || res.TotalEpisodes != 60 || res.MentionCount != 7 || res.ReplyCount != 4 {
		t.Fatalf("unexpected person-person summary: %+v", res)
	}
	if res.Conversations[0].ConvLID != "dm_200" || res.Conversations[0].Category != "dm" || res.Conversations[0].LatestMsgLID != "9001" {
		t.Fatalf("expected DM conversation pinned first with latestMsgLid=9001, got %+v", res.Conversations[0])
	}
	if res.Conversations[1].ConvLID != "g_100" || len(res.Conversations[1].Episodes) != 1 || res.Conversations[1].Episodes[0].MsgLID != "8801" {
		t.Fatalf("unexpected group conversation episodes: %+v", res.Conversations[1])
	}

	res2, err := buildGraphEdgeDetail(context.Background(), client, nil, GraphEdgeDetailReq{
		SourceID: "person:200",
		TargetID: "conv:g_100",
	})
	if err != nil {
		t.Fatalf("buildGraphEdgeDetail(person-conv) failed: %v", err)
	}
	if res2.TotalConversations != 1 || res2.TotalEpisodes != 42 || len(res2.Conversations[0].Episodes) != 1 {
		t.Fatalf("unexpected person-conv detail: %+v", res2)
	}
}
