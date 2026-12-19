package kg

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type graphBuilder struct {
	nodes    []GraphExplorerNode
	nodeIdx  map[string]int
	edges    []GraphExplorerEdge
	seenEdge map[string]struct{}
}

func newGraphBuilder() *graphBuilder {
	return &graphBuilder{
		nodes:    make([]GraphExplorerNode, 0, 64),
		nodeIdx:  make(map[string]int, 64),
		edges:    make([]GraphExplorerEdge, 0, 128),
		seenEdge: make(map[string]struct{}, 128),
	}
}

func (b *graphBuilder) addNode(n GraphExplorerNode) {
	if n.ID == "" {
		return
	}
	if n.Label == "" {
		n.Label = n.ID
	}
	if idx, ok := b.nodeIdx[n.ID]; ok {
		// Merge missing properties without clobbering primary node styling (e.g. 核心本人).
		existing := &b.nodes[idx]
		if existing.Properties == nil && len(n.Properties) > 0 {
			existing.Properties = make(map[string]string, len(n.Properties))
		}
		for k, v := range n.Properties {
			if v != "" && existing.Properties[k] == "" {
				existing.Properties[k] = v
			}
		}
		if existing.LocalPath == "" && n.LocalPath != "" {
			existing.LocalPath = n.LocalPath
		}
		if existing.MediaURL == "" && n.MediaURL != "" {
			existing.MediaURL = n.MediaURL
		}
		if existing.ConvLID == "" && n.ConvLID != "" {
			existing.ConvLID = n.ConvLID
		}
		if existing.MsgLID == "" && n.MsgLID != "" {
			existing.MsgLID = n.MsgLID
		}
		return
	}
	cleaned := make(map[string]string, len(n.Properties))
	for k, v := range n.Properties {
		if tv := strings.TrimSpace(v); tv != "" {
			cleaned[k] = tv
		}
	}
	if len(cleaned) > 0 {
		n.Properties = cleaned
	} else {
		n.Properties = nil
	}
	b.nodeIdx[n.ID] = len(b.nodes)
	b.nodes = append(b.nodes, n)
}

func (b *graphBuilder) hasNode(id string) bool {
	_, ok := b.nodeIdx[id]
	return ok
}

func (b *graphBuilder) addEdge(src, dst, predicate string, weight int, props map[string]string) {
	if src == "" || dst == "" || predicate == "" {
		return
	}
	if !b.hasNode(src) || !b.hasNode(dst) {
		return
	}
	key := src + "->" + dst + "::" + predicate
	if _, ok := b.seenEdge[key]; ok {
		return
	}
	b.seenEdge[key] = struct{}{}
	cleaned := make(map[string]string, len(props))
	for k, v := range props {
		if tv := strings.TrimSpace(v); tv != "" {
			cleaned[k] = tv
		}
	}
	var propMap map[string]string
	if len(cleaned) > 0 {
		propMap = cleaned
	}
	b.edges = append(b.edges, GraphExplorerEdge{
		ID:         fmt.Sprintf("ge_%s_%s_%d", src, dst, len(b.edges)+1),
		Source:     src,
		Target:     dst,
		Predicate:  predicate,
		Weight:     weight,
		Properties: propMap,
	})
}

func formatCountComma(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

func shortNodeLabel(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func buildGraphExplorer(
	ctx context.Context,
	client graphQueryer,
	ds DataSource,
	selfUID string,
	req GraphExplorerReq,
) (GraphExplorerResp, error) {
	t0 := time.Now()
	view := strings.ToLower(strings.TrimSpace(req.View))
	if view != "schema" {
		view = "ego"
	}
	limit := req.Limit
	if limit <= 0 || limit > 150 {
		limit = 95
	}

	if view == "schema" {
		return buildSchemaGraphExplorer(ctx, client, t0)
	}

	focus := strings.TrimSpace(req.FocusNodeID)
	if focus != "" {
		return expandNodeNeighbors(ctx, client, ds, selfUID, focus, limit, t0)
	}
	return buildEgoEcosystemGraph(ctx, client, ds, selfUID, limit, t0)
}

func queryLiveSchemaCounts(ctx context.Context, client graphQueryer) (map[string]int, map[string]int, error) {
	nodeLabels := []string{"Person", "Department", "Conversation", "Episode", "Asset", "DocUnit"}
	edgeLabels := []string{
		"IN_DEPT", "PARENT_OF", "MEMBER_OF", "PARTICIPATED_IN", "IN_CONVERSATION",
		"MENTIONED", "REPLIED_TO", "SENT_ASSET", "SHARED_ASSET", "HAS_UNIT",
	}

	nodeCounts := make(map[string]int, len(nodeLabels))
	edgeCounts := make(map[string]int, len(edgeLabels))
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup

	for _, lbl := range nodeLabels {
		lbl := lbl
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr, err := client.Query(ctx, "MATCH (n:"+lbl+") RETURN count(n) AS c", nil)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			if len(qr.Rows) > 0 {
				c := int(asInt64(qr.Rows[0]["c"]))
				mu.Lock()
				nodeCounts[lbl] = c
				mu.Unlock()
			}
		}()
	}
	for _, rel := range edgeLabels {
		rel := rel
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr, err := client.Query(ctx, "MATCH ()-[r:"+rel+"]->() RETURN count(r) AS c", nil)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			if len(qr.Rows) > 0 {
				c := int(asInt64(qr.Rows[0]["c"]))
				mu.Lock()
				edgeCounts[rel] = c
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return nodeCounts, edgeCounts, firstErr
}

func buildSchemaGraphExplorer(ctx context.Context, client graphQueryer, t0 time.Time) (GraphExplorerResp, error) {
	nc, ec, err := queryLiveSchemaCounts(ctx, client)
	if err != nil {
		return GraphExplorerResp{}, err
	}
	totalNodes := 0
	for _, v := range nc {
		totalNodes += v
	}
	totalEdges := 0
	for _, v := range ec {
		totalEdges += v
	}

	b := newGraphBuilder()
	b.addNode(GraphExplorerNode{
		ID:    "schema:Person",
		Label: fmt.Sprintf("联系人 (%s)", formatCountComma(nc["Person"])),
		Type:  "核心实体",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["Person"]),
			"关键信息": "姓名、部门、二级单位、岗位",
			"说明":   "通讯录人物与对话参与者",
		},
	})
	b.addNode(GraphExplorerNode{
		ID:    "schema:Department",
		Label: fmt.Sprintf("组织部门 (%s)", formatCountComma(nc["Department"])),
		Type:  "组织架构",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["Department"]),
			"关键信息": "部门名称、上下级层级、完整路径",
			"说明":   "完整企业组织架构树",
		},
	})
	b.addNode(GraphExplorerNode{
		ID:    "schema:Conversation",
		Label: fmt.Sprintf("会话与群聊 (%s)", formatCountComma(nc["Conversation"])),
		Type:  "对话载体",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["Conversation"]),
			"关键信息": "群聊/单聊名称、会话类型",
			"说明":   "沟通发生的核心场域",
		},
	})
	b.addNode(GraphExplorerNode{
		ID:    "schema:Episode",
		Label: fmt.Sprintf("对话段 (%s)", formatCountComma(nc["Episode"])),
		Type:  "语义索引层",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["Episode"]),
			"关键信息": "时间窗口摘要、起止时间、语义向量",
			"说明":   "按上下文窗口聚合的对话语义块",
		},
	})
	b.addNode(GraphExplorerNode{
		ID:    "schema:Asset",
		Label: fmt.Sprintf("图片与文件 (%s)", formatCountComma(nc["Asset"])),
		Type:  "多模态资产",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["Asset"]),
			"关键信息": "文件名、类型、视觉/语音语义向量",
			"说明":   "图片、文档、语音与视频资产",
		},
	})
	b.addNode(GraphExplorerNode{
		ID:    "schema:DocUnit",
		Label: fmt.Sprintf("文档切片 (%s)", formatCountComma(nc["DocUnit"])),
		Type:  "语义索引层",
		Kind:  "schema",
		Properties: map[string]string{
			"节点数量": formatCountComma(nc["DocUnit"]),
			"关键信息": "正文段落、页码、扫描页视觉向量",
			"说明":   "深度解析的文档语义单元",
		},
	})

	type schemaEdgeDef struct {
		src, dst, rel, label, desc string
	}
	defs := []schemaEdgeDef{
		{"schema:Person", "schema:Department", "IN_DEPT", "所属部门", "人员隶属组织部门"},
		{"schema:Department", "schema:Department", "PARENT_OF", "下辖部门", "上下级部门层级树"},
		{"schema:Person", "schema:Conversation", "MEMBER_OF", "群组成员", "联系人归属会话"},
		{"schema:Person", "schema:Episode", "PARTICIPATED_IN", "参与对话", "联系人参与某段上下文对话"},
		{"schema:Episode", "schema:Conversation", "IN_CONVERSATION", "归属会话", "对话段发生的单聊或群聊"},
		{"schema:Person", "schema:Person", "MENTIONED", "@提及", "群内直接 @ 提及互动"},
		{"schema:Person", "schema:Person", "REPLIED_TO", "引用回复", "直接引用回复互动"},
		{"schema:Person", "schema:Asset", "SENT_ASSET", "发送文件/媒体", "联系人发送的图片、文档、语音或视频"},
		{"schema:Episode", "schema:Asset", "SHARED_ASSET", "共享资产", "对话段中附带的多模态资产"},
		{"schema:Asset", "schema:DocUnit", "HAS_UNIT", "包含切片", "文档拆解出的文本切片与视觉页"},
	}
	for _, d := range defs {
		cnt := ec[d.rel]
		b.addEdge(d.src, d.dst, fmt.Sprintf("%s (%s)", d.label, formatCountComma(cnt)), cnt, map[string]string{
			"关系含义": d.desc,
			"关系数量": formatCountComma(cnt),
		})
	}

	return GraphExplorerResp{
		View:            "schema",
		Title:           "存储模型",
		Subtitle:        fmt.Sprintf("当前图谱共 %s 个实体节点 · %s 条关系边", formatCountComma(totalNodes), formatCountComma(totalEdges)),
		TotalStoreNodes: totalNodes,
		TotalStoreEdges: totalEdges,
		Nodes:           b.nodes,
		Edges:           b.edges,
		ElapsedMs:       time.Since(t0).Milliseconds(),
	}, nil
}

func buildEgoEcosystemGraph(
	ctx context.Context,
	client graphQueryer,
	ds DataSource,
	selfUID string,
	limit int,
	t0 time.Time,
) (GraphExplorerResp, error) {
	b := newGraphBuilder()

	// Fallback to the most active person if selfUID is unavailable.
	anchorUID := strings.TrimSpace(selfUID)
	if anchorUID == "" {
		qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)
			WHERE COALESCE(p.name, '') <> ''
			RETURN p.uid AS uid, count(e) AS cnt
			ORDER BY cnt DESC LIMIT 1
		`, nil)
		if err != nil {
			return GraphExplorerResp{}, err
		}
		if len(qr.Rows) > 0 {
			anchorUID = asString(qr.Rows[0]["uid"])
		}
	}

	// Count totals concurrently for the summary badge.
	var totalNodes, totalEdges int
	var countErr error
	var countWG sync.WaitGroup
	countWG.Add(1)
	go func() {
		defer countWG.Done()
		nc, ec, err := queryLiveSchemaCounts(ctx, client)
		if err != nil {
			countErr = err
			return
		}
		for _, v := range nc {
			totalNodes += v
		}
		for _, v := range ec {
			totalEdges += v
		}
	}()

	if anchorUID == "" {
		countWG.Wait()
		if countErr != nil {
			return GraphExplorerResp{}, countErr
		}
		return GraphExplorerResp{
			View:            "ego",
			Title:           "协作生态",
			Subtitle:        "暂无足够的对话关系数据",
			TotalStoreNodes: totalNodes,
			TotalStoreEdges: totalEdges,
			Nodes:           b.nodes,
			Edges:           b.edges,
			ElapsedMs:       time.Since(t0).Milliseconds(),
		}, nil
	}

	// 1. Self node
	selfNodeID := "person:" + anchorUID
	if qr, err := client.Query(ctx, `
		MATCH (p:Person {uid: $uid})
		RETURN p.uid AS uid, COALESCE(p.name, '') AS name, COALESCE(p.dept, '') AS dept,
		       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job
		LIMIT 1
	`, map[string]any{"uid": anchorUID}); err != nil {
		countWG.Wait()
		return GraphExplorerResp{}, err
	} else if len(qr.Rows) > 0 {
		r := qr.Rows[0]
		name := strings.TrimSpace(asString(r["name"]))
		if name == "" {
			name = "我"
		} else if anchorUID == selfUID {
			name += " (我)"
		}
		b.addNode(GraphExplorerNode{
			ID:         selfNodeID,
			Label:      name,
			Type:       "核心本人",
			Kind:       "person",
			UID:        anchorUID,
			Expandable: true,
			Properties: map[string]string{
				"部门":   asString(r["dept"]),
				"二级单位": asString(r["l2"]),
				"岗位":   asString(r["job"]),
			},
		})
	}

	// 2. Top co-occurring collaborators with anchor (default 95 -> ~300 total ecosystem nodes)
	peerUIDs := make([]string, 0, limit+25)
	peerSet := make(map[string]struct{}, limit+25)
	peerShared := make(map[string]int, limit)
	if qr, err := client.Query(ctx, `
		MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(p:Person)
		WHERE p.uid <> $suid AND COALESCE(p.name, '') <> ''
		RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
		       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job,
		       count(DISTINCT e) AS shared_eps
		ORDER BY shared_eps DESC LIMIT $lim
	`, map[string]any{"suid": anchorUID, "lim": limit}); err != nil {
		countWG.Wait()
		return GraphExplorerResp{}, err
	} else {
		for idx, r := range qr.Rows {
			uid := asString(r["uid"])
			if uid == "" {
				continue
			}
			shared := int(asInt64(r["shared_eps"]))
			peerUIDs = append(peerUIDs, uid)
			peerSet[uid] = struct{}{}
			peerShared[uid] = shared
			pid := "person:" + uid
			b.addNode(GraphExplorerNode{
				ID:         pid,
				Label:      asString(r["name"]),
				Type:       "协作者",
				Kind:       "person",
				UID:        uid,
				Expandable: true,
				Properties: map[string]string{
					"部门":    asString(r["dept"]),
					"二级单位":  asString(r["l2"]),
					"岗位":    asString(r["job"]),
					"共同对话段": formatCountComma(shared),
				},
			})
			// Connect top 40 closest collaborators directly to Self; further peers link via groups/depts/mentions (with fallback below).
			if idx < 40 {
				b.addEdge(selfNodeID, pid, fmt.Sprintf("协作 %d 段", shared), shared, map[string]string{
					"共同对话段": formatCountComma(shared),
				})
			}
		}
	}

	// 2b. Pull in top cross-department active bridge peers so adjacent teams appear in the ecosystem
	if qr, err := client.Query(ctx, `
		MATCH (a:Person)-[r:MENTIONED]->(b:Person)
		WHERE COALESCE(a.name, '') <> '' AND COALESCE(b.name, '') <> '' AND a.uid <> b.uid
		  AND COALESCE(a.dept_id, '') <> '' AND COALESCE(b.dept_id, '') <> '' AND a.dept_id <> b.dept_id
		RETURN a.uid AS auid, a.name AS aname, COALESCE(a.dept, '') AS adept, COALESCE(a.l2_dept, '') AS al2, COALESCE(a.job, '') AS ajob,
		       b.uid AS buid, b.name AS bname, COALESCE(b.dept, '') AS bdept, COALESCE(b.l2_dept, '') AS bl2, COALESCE(b.job, '') AS bjob,
		       count(r) AS cnt
		ORDER BY cnt DESC LIMIT 20
	`, nil); err == nil {
		for _, r := range qr.Rows {
			cnt := int(asInt64(r["cnt"]))
			if cnt < 2 {
				continue
			}
			auid, buid := asString(r["auid"]), asString(r["buid"])
			if auid != "" && auid != anchorUID {
				if _, ok := peerSet[auid]; !ok {
					peerSet[auid] = struct{}{}
					peerUIDs = append(peerUIDs, auid)
				}
				b.addNode(GraphExplorerNode{
					ID: "person:" + auid, Label: asString(r["aname"]), Type: "协作者", Kind: "person", UID: auid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["adept"]), "二级单位": asString(r["al2"]), "岗位": asString(r["ajob"])},
				})
			}
			if buid != "" && buid != anchorUID {
				if _, ok := peerSet[buid]; !ok {
					peerSet[buid] = struct{}{}
					peerUIDs = append(peerUIDs, buid)
				}
				b.addNode(GraphExplorerNode{
					ID: "person:" + buid, Label: asString(r["bname"]), Type: "协作者", Kind: "person", UID: buid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["bdept"]), "二级单位": asString(r["bl2"]), "岗位": asString(r["bjob"])},
				})
			}
			if auid != "" && buid != "" {
				b.addEdge("person:"+auid, "person:"+buid, fmt.Sprintf("@提及 ×%d", cnt), cnt, map[string]string{"互动次数": strconv.Itoa(cnt)})
			}
		}
	}

	allUIDs := make([]string, 0, len(peerUIDs)+1)
	allUIDs = append(allUIDs, anchorUID)
	allUIDs = append(allUIDs, peerUIDs...)

	// 3. Direct @mentions & replies among anchor + collaborators
	for _, spec := range []struct {
		rel   string
		label string
	}{
		{"MENTIONED", "@提及"},
		{"REPLIED_TO", "回复"},
	} {
		if qr, err := client.Query(ctx, `
			MATCH (a:Person)-[r:`+spec.rel+`]->(b:Person)
			WHERE a.uid IN $uids AND b.uid IN $uids AND a.uid <> b.uid
			RETURN a.uid AS src, b.uid AS dst, count(r) AS cnt
			ORDER BY cnt DESC LIMIT 90
		`, map[string]any{"uids": allUIDs}); err == nil {
			for _, r := range qr.Rows {
				cnt := int(asInt64(r["cnt"]))
				if cnt < 2 {
					continue
				}
				b.addEdge(
					"person:"+asString(r["src"]),
					"person:"+asString(r["dst"]),
					fmt.Sprintf("%s ×%d", spec.label, cnt),
					cnt,
					map[string]string{"互动次数": strconv.Itoa(cnt)},
				)
			}
		}
	}

	// 4. Departments of anchor + collaborators, plus 1-level parent org hierarchy
	deptIDs := make([]string, 0, 64)
	deptSeen := make(map[string]struct{}, 64)
	if qr, err := client.Query(ctx, `
		MATCH (p:Person)-[:IN_DEPT]->(d:Department)
		WHERE p.uid IN $uids AND COALESCE(d.name, '') <> ''
		RETURN p.uid AS uid, d.dept_id AS did, d.name AS dname,
		       COALESCE(d.l2_name, '') AS l2, COALESCE(d.path, '') AS path
		LIMIT 200
	`, map[string]any{"uids": allUIDs}); err == nil {
		for _, r := range qr.Rows {
			did := asString(r["did"])
			if did == "" {
				continue
			}
			if _, ok := deptSeen[did]; !ok {
				deptSeen[did] = struct{}{}
				deptIDs = append(deptIDs, did)
			}
			nid := "dept:" + did
			b.addNode(GraphExplorerNode{
				ID:         nid,
				Label:      asString(r["dname"]),
				Type:       "组织部门",
				Kind:       "dept",
				Expandable: true,
				Properties: map[string]string{
					"二级单位": asString(r["l2"]),
					"完整路径": asString(r["path"]),
				},
			})
			b.addEdge("person:"+asString(r["uid"]), nid, "所属部门", 1, nil)
		}
	}
	if len(deptIDs) > 0 {
		if qr, err := client.Query(ctx, `
			MATCH (p:Department)-[:PARENT_OF]->(c:Department)
			WHERE c.dept_id IN $dids AND COALESCE(p.name, '') <> ''
			RETURN p.dept_id AS pid, p.name AS pname, COALESCE(p.l2_name, '') AS pl2, COALESCE(p.path, '') AS ppath,
			       c.dept_id AS cid
			LIMIT 60
		`, map[string]any{"dids": deptIDs}); err == nil {
			for _, r := range qr.Rows {
				pid := asString(r["pid"])
				cid := asString(r["cid"])
				if pid == "" || cid == "" {
					continue
				}
				b.addNode(GraphExplorerNode{
					ID:         "dept:" + pid,
					Label:      asString(r["pname"]),
					Type:       "组织部门",
					Kind:       "dept",
					Expandable: true,
					Properties: map[string]string{
						"二级单位": asString(r["pl2"]),
						"完整路径": asString(r["ppath"]),
					},
				})
				b.addEdge("dept:"+pid, "dept:"+cid, "下辖部门", 1, nil)
			}
		}
	}

	// 5. Top active groups for anchor (36) + top org-wide active groups (12)
	grpCIDs := make([]string, 0, 48)
	grpSeen := make(map[string]struct{}, 48)
	egoGroupEpCnt := make(map[string]int, 36)
	if qr, err := client.Query(ctx, `
		MATCH (me:Person {uid: $suid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
		WHERE c.category = 'group' AND COALESCE(c.title, '') <> ''
		RETURN c.conv_id AS cid, c.title AS title, count(DISTINCT e) AS ep_cnt
		ORDER BY ep_cnt DESC LIMIT 36
	`, map[string]any{"suid": anchorUID}); err == nil {
		for idx, r := range qr.Rows {
			cid := asString(r["cid"])
			if cid == "" {
				continue
			}
			epCnt := int(asInt64(r["ep_cnt"]))
			grpSeen[cid] = struct{}{}
			grpCIDs = append(grpCIDs, cid)
			egoGroupEpCnt[cid] = epCnt
			gid := "conv:" + cid
			b.addNode(GraphExplorerNode{
				ID:         gid,
				Label:      shortNodeLabel(asString(r["title"]), 20),
				Type:       "高频群聊",
				Kind:       "conv",
				ConvLID:    cid,
				Expandable: true,
				Properties: map[string]string{
					"群名称":   asString(r["title"]),
					"参与对话段": formatCountComma(epCnt),
				},
			})
			if idx < 20 {
				b.addEdge(selfNodeID, gid, fmt.Sprintf("活跃 %d 段", epCnt), epCnt, map[string]string{
					"参与对话段": formatCountComma(epCnt),
				})
			}
		}
	}
	if qr, err := client.Query(ctx, `
		MATCH (e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
		WHERE c.category = 'group' AND COALESCE(c.title, '') <> ''
		RETURN c.conv_id AS cid, c.title AS title, count(e) AS ep_cnt
		ORDER BY ep_cnt DESC LIMIT 20
	`, nil); err == nil {
		added := 0
		for _, r := range qr.Rows {
			cid := asString(r["cid"])
			if cid == "" {
				continue
			}
			if _, ok := grpSeen[cid]; ok {
				continue
			}
			grpSeen[cid] = struct{}{}
			grpCIDs = append(grpCIDs, cid)
			epCnt := int(asInt64(r["ep_cnt"]))
			b.addNode(GraphExplorerNode{
				ID:         "conv:" + cid,
				Label:      shortNodeLabel(asString(r["title"]), 20),
				Type:       "高频群聊",
				Kind:       "conv",
				ConvLID:    cid,
				Expandable: true,
				Properties: map[string]string{
					"群名称":  asString(r["title"]),
					"总对话段": formatCountComma(epCnt),
				},
			})
			added++
			if added >= 12 {
				break
			}
		}
	}

	// 6. Collaborator participation + shared core files inside those groups
	if len(grpCIDs) > 0 {
		if qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE p.uid IN $uids AND c.conv_id IN $cids AND p.uid <> $suid
			RETURN p.uid AS uid, c.conv_id AS cid, count(DISTINCT e) AS cnt
			ORDER BY cnt DESC LIMIT 180
		`, map[string]any{"uids": allUIDs, "cids": grpCIDs, "suid": anchorUID}); err == nil {
			for _, r := range qr.Rows {
				cnt := int(asInt64(r["cnt"]))
				if cnt < 3 {
					continue
				}
				b.addEdge(
					"person:"+asString(r["uid"]),
					"conv:"+asString(r["cid"]),
					fmt.Sprintf("活跃 ×%d", cnt),
					cnt,
					map[string]string{"群内对话段": strconv.Itoa(cnt)},
				)
			}
		}

		if qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:SENT_ASSET]->(a:Asset)<-[:SHARED_ASSET]-(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE c.conv_id IN $cids AND a.modality = 'file' AND COALESCE(a.file_name, '') <> ''
			RETURN a.asset_id AS aid, a.file_name AS fname, COALESCE(a.file_ext, '') AS ext,
			       COALESCE(a.local_path, '') AS local_path, COALESCE(a.msg_lid, '') AS msg_lid,
			       p.uid AS suid, COALESCE(p.name, '') AS sname, c.conv_id AS cid, count(DISTINCT e) AS cnt
			ORDER BY cnt DESC LIMIT 65
		`, map[string]any{"cids": grpCIDs}); err == nil {
			for _, r := range qr.Rows {
				aid := asString(r["aid"])
				fname := strings.TrimSpace(asString(r["fname"]))
				if aid == "" || fname == "" {
					continue
				}
				localPath := strings.TrimSpace(asString(r["local_path"]))
				mediaURL := ""
				if ds != nil && localPath != "" {
					mediaURL = ds.ResolveMediaURL(localPath)
				}
				nid := "asset:" + aid
				cid := asString(r["cid"])
				b.addNode(GraphExplorerNode{
					ID:         nid,
					Label:      shortNodeLabel(fname, 18),
					Type:       "核心文档",
					Kind:       "asset",
					ConvLID:    cid,
					MsgLID:     asString(r["msg_lid"]),
					FileName:   fname,
					FileExt:    strings.TrimSpace(asString(r["ext"])),
					LocalPath:  localPath,
					MediaURL:   mediaURL,
					Expandable: true,
					Properties: map[string]string{
						"完整文件名": fname,
						"文件格式":  strings.ToUpper(strings.TrimSpace(asString(r["ext"]))),
						"分享人":   asString(r["sname"]),
					},
				})
				b.addEdge(nid, "conv:"+cid, "流转于群聊", 1, nil)
				if suid := asString(r["suid"]); suid != "" && b.hasNode("person:"+suid) {
					b.addEdge("person:"+suid, nid, "分享文档", 1, nil)
				}
			}
		}
	}

	// Ensure no collaborator or personal group is left disconnected, and drop any degree-0 org-wide groups.
	connected := make(map[string]struct{}, len(b.nodes))
	for _, e := range b.edges {
		connected[e.Source] = struct{}{}
		connected[e.Target] = struct{}{}
	}
	for uid, shared := range peerShared {
		pid := "person:" + uid
		if _, ok := connected[pid]; !ok {
			b.addEdge(selfNodeID, pid, fmt.Sprintf("协作 %d 段", shared), shared, map[string]string{
				"共同对话段": formatCountComma(shared),
			})
			connected[pid] = struct{}{}
			connected[selfNodeID] = struct{}{}
		}
	}
	for cid, epCnt := range egoGroupEpCnt {
		gid := "conv:" + cid
		if _, ok := connected[gid]; !ok {
			b.addEdge(selfNodeID, gid, fmt.Sprintf("活跃 %d 段", epCnt), epCnt, map[string]string{
				"参与对话段": formatCountComma(epCnt),
			})
			connected[gid] = struct{}{}
			connected[selfNodeID] = struct{}{}
		}
	}
	filteredNodes := b.nodes[:0]
	for _, n := range b.nodes {
		if n.ID == selfNodeID {
			filteredNodes = append(filteredNodes, n)
			continue
		}
		if _, ok := connected[n.ID]; ok {
			filteredNodes = append(filteredNodes, n)
		}
	}
	b.nodes = filteredNodes

	countWG.Wait()
	if ctx.Err() != nil {
		return GraphExplorerResp{}, ctx.Err()
	}
	return GraphExplorerResp{
		View:            "ego",
		Title:           "协作生态",
		Subtitle:        "紧密协作者 ↔ 组织部门 ↔ 高频群聊 ↔ 核心文档",
		TotalStoreNodes: totalNodes,
		TotalStoreEdges: totalEdges,
		Nodes:           b.nodes,
		Edges:           b.edges,
		ElapsedMs:       time.Since(t0).Milliseconds(),
	}, nil
}

// expandNodeNeighbors returns the 1-hop real RelateDB neighborhood around any clicked person, dept, conv, or asset node.
func expandNodeNeighbors(
	ctx context.Context,
	client graphQueryer,
	ds DataSource,
	selfUID string,
	focusNodeID string,
	limit int,
	t0 time.Time,
) (GraphExplorerResp, error) {
	b := newGraphBuilder()
	kind, rawID, ok := strings.Cut(focusNodeID, ":")
	if !ok || rawID == "" {
		return GraphExplorerResp{View: "ego", Nodes: b.nodes, Edges: b.edges, ElapsedMs: time.Since(t0).Milliseconds()}, nil
	}
	if limit > 24 {
		limit = 24
	}

	switch kind {
	case "person":
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})
			RETURN p.uid AS uid, COALESCE(p.name, '') AS name, COALESCE(p.dept, '') AS dept,
			       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job
			LIMIT 1
		`, map[string]any{"uid": rawID}); err != nil {
			return GraphExplorerResp{}, err
		} else if len(qr.Rows) > 0 {
			r := qr.Rows[0]
			nType := "协作者"
			label := asString(r["name"])
			if rawID == selfUID {
				nType = "核心本人"
				if label != "" {
					label += " (我)"
				}
			}
			b.addNode(GraphExplorerNode{
				ID: focusNodeID, Label: label, Type: nType, Kind: "person", UID: rawID, Expandable: true,
				Properties: map[string]string{"部门": asString(r["dept"]), "二级单位": asString(r["l2"]), "岗位": asString(r["job"])},
			})
		}
		// Top co-occurring peers
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(other:Person)
			WHERE other.uid <> $uid AND COALESCE(other.name, '') <> ''
			RETURN other.uid AS uid, other.name AS name, COALESCE(other.dept, '') AS dept,
			       COALESCE(other.l2_dept, '') AS l2, COALESCE(other.job, '') AS job,
			       count(DISTINCT e) AS cnt
			ORDER BY cnt DESC LIMIT $lim
		`, map[string]any{"uid": rawID, "lim": max(1, limit/2)}); err == nil {
			for _, r := range qr.Rows {
				ouid := asString(r["uid"])
				cnt := int(asInt64(r["cnt"]))
				oid := "person:" + ouid
				b.addNode(GraphExplorerNode{
					ID: oid, Label: asString(r["name"]), Type: "协作者", Kind: "person", UID: ouid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["dept"]), "二级单位": asString(r["l2"]), "岗位": asString(r["job"])},
				})
				b.addEdge(focusNodeID, oid, fmt.Sprintf("协作 %d 段", cnt), cnt, nil)
			}
		}
		// Department
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:IN_DEPT]->(d:Department)
			WHERE COALESCE(d.name, '') <> ''
			RETURN d.dept_id AS did, d.name AS name, COALESCE(d.l2_name, '') AS l2, COALESCE(d.path, '') AS path
			LIMIT 3
		`, map[string]any{"uid": rawID}); err == nil {
			for _, r := range qr.Rows {
				did := "dept:" + asString(r["did"])
				b.addNode(GraphExplorerNode{
					ID: did, Label: asString(r["name"]), Type: "组织部门", Kind: "dept", Expandable: true,
					Properties: map[string]string{"二级单位": asString(r["l2"]), "完整路径": asString(r["path"])},
				})
				b.addEdge(focusNodeID, did, "所属部门", 1, nil)
			}
		}
		// Active groups
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE c.category = 'group' AND COALESCE(c.title, '') <> ''
			RETURN c.conv_id AS cid, c.title AS title, count(DISTINCT e) AS cnt
			ORDER BY cnt DESC LIMIT 10
		`, map[string]any{"uid": rawID}); err == nil {
			for _, r := range qr.Rows {
				cid := asString(r["cid"])
				cnt := int(asInt64(r["cnt"]))
				gid := "conv:" + cid
				b.addNode(GraphExplorerNode{
					ID: gid, Label: shortNodeLabel(asString(r["title"]), 22), Type: "高频群聊", Kind: "conv", ConvLID: cid, Expandable: true,
					Properties: map[string]string{"群名称": asString(r["title"]), "参与对话段": formatCountComma(cnt)},
				})
				b.addEdge(focusNodeID, gid, fmt.Sprintf("活跃 %d 段", cnt), cnt, nil)
			}
		}
		// Shared documents
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:SENT_ASSET]->(a:Asset)
			WHERE a.modality = 'file' AND COALESCE(a.file_name, '') <> ''
			OPTIONAL MATCH (e:Episode)-[:SHARED_ASSET]->(a)
			RETURN a.asset_id AS aid, a.file_name AS fname, COALESCE(a.file_ext, '') AS ext,
			       COALESCE(a.local_path, '') AS local_path, COALESCE(a.msg_lid, '') AS msg_lid,
			       COALESCE(e.conv_id, '') AS cid
			LIMIT 5
		`, map[string]any{"uid": rawID}); err == nil {
			for _, r := range qr.Rows {
				aid := asString(r["aid"])
				fname := strings.TrimSpace(asString(r["fname"]))
				if aid == "" || fname == "" {
					continue
				}
				lp := strings.TrimSpace(asString(r["local_path"]))
				mu := ""
				if ds != nil && lp != "" {
					mu = ds.ResolveMediaURL(lp)
				}
				nid := "asset:" + aid
				b.addNode(GraphExplorerNode{
					ID: nid, Label: shortNodeLabel(fname, 20), Type: "核心文档", Kind: "asset",
					ConvLID: asString(r["cid"]), MsgLID: asString(r["msg_lid"]),
					FileName: fname, FileExt: strings.TrimSpace(asString(r["ext"])),
					LocalPath: lp, MediaURL: mu, Expandable: true,
					Properties: map[string]string{"完整文件名": fname, "文件格式": strings.ToUpper(strings.TrimSpace(asString(r["ext"])))},
				})
				b.addEdge(focusNodeID, nid, "分享文档", 1, nil)
			}
		}

	case "dept":
		if qr, err := client.Query(ctx, `
			MATCH (d:Department {dept_id: $did})
			RETURN d.name AS name, COALESCE(d.l2_name, '') AS l2, COALESCE(d.path, '') AS path
			LIMIT 1
		`, map[string]any{"did": rawID}); err != nil {
			return GraphExplorerResp{}, err
		} else if len(qr.Rows) > 0 {
			r := qr.Rows[0]
			b.addNode(GraphExplorerNode{
				ID: focusNodeID, Label: asString(r["name"]), Type: "组织部门", Kind: "dept", Expandable: true,
				Properties: map[string]string{"二级单位": asString(r["l2"]), "完整路径": asString(r["path"])},
			})
		}
		// Parent & child departments
		if qr, err := client.Query(ctx, `
			MATCH (p:Department)-[:PARENT_OF]->(d:Department {dept_id: $did})
			WHERE COALESCE(p.name, '') <> ''
			RETURN p.dept_id AS did, p.name AS name, COALESCE(p.l2_name, '') AS l2, COALESCE(p.path, '') AS path
			LIMIT 2
		`, map[string]any{"did": rawID}); err == nil {
			for _, r := range qr.Rows {
				pid := "dept:" + asString(r["did"])
				b.addNode(GraphExplorerNode{
					ID: pid, Label: asString(r["name"]), Type: "组织部门", Kind: "dept", Expandable: true,
					Properties: map[string]string{"二级单位": asString(r["l2"]), "完整路径": asString(r["path"])},
				})
				b.addEdge(pid, focusNodeID, "下辖部门", 1, nil)
			}
		}
		if qr, err := client.Query(ctx, `
			MATCH (d:Department {dept_id: $did})-[:PARENT_OF]->(c:Department)
			WHERE COALESCE(c.name, '') <> ''
			RETURN c.dept_id AS did, c.name AS name, COALESCE(c.l2_name, '') AS l2, COALESCE(c.path, '') AS path
			LIMIT 8
		`, map[string]any{"did": rawID}); err == nil {
			for _, r := range qr.Rows {
				cid := "dept:" + asString(r["did"])
				b.addNode(GraphExplorerNode{
					ID: cid, Label: asString(r["name"]), Type: "组织部门", Kind: "dept", Expandable: true,
					Properties: map[string]string{"二级单位": asString(r["l2"]), "完整路径": asString(r["path"])},
				})
				b.addEdge(focusNodeID, cid, "下辖部门", 1, nil)
			}
		}
		// Top active members of this dept
		if qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:IN_DEPT]->(d:Department {dept_id: $did})
			WHERE COALESCE(p.name, '') <> ''
			OPTIONAL MATCH (p)-[:PARTICIPATED_IN]->(e:Episode)
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
			       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job, count(e) AS cnt
			ORDER BY cnt DESC LIMIT 10
		`, map[string]any{"did": rawID}); err == nil {
			for _, r := range qr.Rows {
				uid := asString(r["uid"])
				pid := "person:" + uid
				b.addNode(GraphExplorerNode{
					ID: pid, Label: asString(r["name"]), Type: "协作者", Kind: "person", UID: uid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["dept"]), "二级单位": asString(r["l2"]), "岗位": asString(r["job"])},
				})
				b.addEdge(pid, focusNodeID, "所属部门", 1, nil)
			}
		}

	case "conv":
		if qr, err := client.Query(ctx, `
			MATCH (c:Conversation {conv_id: $cid})
			RETURN COALESCE(c.title, '') AS title
			LIMIT 1
		`, map[string]any{"cid": rawID}); err != nil {
			return GraphExplorerResp{}, err
		} else if len(qr.Rows) > 0 {
			title := asString(qr.Rows[0]["title"])
			b.addNode(GraphExplorerNode{
				ID: focusNodeID, Label: shortNodeLabel(title, 22), Type: "高频群聊", Kind: "conv", ConvLID: rawID, Expandable: true,
				Properties: map[string]string{"群名称": title},
			})
		}
		if qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})
			WHERE COALESCE(p.name, '') <> ''
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
			       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job, count(DISTINCT e) AS cnt
			ORDER BY cnt DESC LIMIT 10
		`, map[string]any{"cid": rawID}); err == nil {
			for _, r := range qr.Rows {
				uid := asString(r["uid"])
				cnt := int(asInt64(r["cnt"]))
				pid := "person:" + uid
				b.addNode(GraphExplorerNode{
					ID: pid, Label: asString(r["name"]), Type: "协作者", Kind: "person", UID: uid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["dept"]), "二级单位": asString(r["l2"]), "岗位": asString(r["job"])},
				})
				b.addEdge(pid, focusNodeID, fmt.Sprintf("活跃 ×%d", cnt), cnt, nil)
			}
		}
		if qr, err := client.Query(ctx, `
			MATCH (a:Asset)<-[:SHARED_ASSET]-(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})
			WHERE a.modality = 'file' AND COALESCE(a.file_name, '') <> ''
			OPTIONAL MATCH (p:Person)-[:SENT_ASSET]->(a)
			RETURN a.asset_id AS aid, a.file_name AS fname, COALESCE(a.file_ext, '') AS ext,
			       COALESCE(a.local_path, '') AS local_path, COALESCE(a.msg_lid, '') AS msg_lid,
			       COALESCE(p.name, '') AS sname
			LIMIT 6
		`, map[string]any{"cid": rawID}); err == nil {
			for _, r := range qr.Rows {
				aid := asString(r["aid"])
				fname := strings.TrimSpace(asString(r["fname"]))
				if aid == "" || fname == "" {
					continue
				}
				lp := strings.TrimSpace(asString(r["local_path"]))
				mu := ""
				if ds != nil && lp != "" {
					mu = ds.ResolveMediaURL(lp)
				}
				nid := "asset:" + aid
				b.addNode(GraphExplorerNode{
					ID: nid, Label: shortNodeLabel(fname, 20), Type: "核心文档", Kind: "asset",
					ConvLID: rawID, MsgLID: asString(r["msg_lid"]),
					FileName: fname, FileExt: strings.TrimSpace(asString(r["ext"])),
					LocalPath: lp, MediaURL: mu, Expandable: true,
					Properties: map[string]string{"完整文件名": fname, "文件格式": strings.ToUpper(strings.TrimSpace(asString(r["ext"]))), "分享人": asString(r["sname"])},
				})
				b.addEdge(nid, focusNodeID, "流转于群聊", 1, nil)
			}
		}

	case "asset":
		if qr, err := client.Query(ctx, `
			MATCH (a:Asset {asset_id: $aid})
			RETURN COALESCE(a.file_name, '') AS fname, COALESCE(a.file_ext, '') AS ext,
			       COALESCE(a.local_path, '') AS local_path, COALESCE(a.msg_lid, '') AS msg_lid
			LIMIT 1
		`, map[string]any{"aid": rawID}); err != nil {
			return GraphExplorerResp{}, err
		} else if len(qr.Rows) > 0 {
			r := qr.Rows[0]
			fname := strings.TrimSpace(asString(r["fname"]))
			lp := strings.TrimSpace(asString(r["local_path"]))
			mu := ""
			if ds != nil && lp != "" {
				mu = ds.ResolveMediaURL(lp)
			}
			b.addNode(GraphExplorerNode{
				ID: focusNodeID, Label: shortNodeLabel(fname, 20), Type: "核心文档", Kind: "asset",
				MsgLID: asString(r["msg_lid"]), FileName: fname, FileExt: strings.TrimSpace(asString(r["ext"])),
				LocalPath: lp, MediaURL: mu, Expandable: true,
				Properties: map[string]string{"完整文件名": fname, "文件格式": strings.ToUpper(strings.TrimSpace(asString(r["ext"])))},
			})
		}
		if qr, err := client.Query(ctx, `
			MATCH (p:Person)-[:SENT_ASSET]->(a:Asset {asset_id: $aid})
			WHERE COALESCE(p.name, '') <> ''
			RETURN p.uid AS uid, p.name AS name, COALESCE(p.dept, '') AS dept,
			       COALESCE(p.l2_dept, '') AS l2, COALESCE(p.job, '') AS job
			LIMIT 5
		`, map[string]any{"aid": rawID}); err == nil {
			for _, r := range qr.Rows {
				uid := asString(r["uid"])
				pid := "person:" + uid
				b.addNode(GraphExplorerNode{
					ID: pid, Label: asString(r["name"]), Type: "协作者", Kind: "person", UID: uid, Expandable: true,
					Properties: map[string]string{"部门": asString(r["dept"]), "二级单位": asString(r["l2"]), "岗位": asString(r["job"])},
				})
				b.addEdge(pid, focusNodeID, "分享文档", 1, nil)
			}
		}
		if qr, err := client.Query(ctx, `
			MATCH (a:Asset {asset_id: $aid})<-[:SHARED_ASSET]-(e:Episode)-[:IN_CONVERSATION]->(c:Conversation)
			WHERE COALESCE(c.title, '') <> ''
			RETURN c.conv_id AS cid, c.title AS title
			LIMIT 6
		`, map[string]any{"aid": rawID}); err == nil {
			for _, r := range qr.Rows {
				cid := asString(r["cid"])
				gid := "conv:" + cid
				b.addNode(GraphExplorerNode{
					ID: gid, Label: shortNodeLabel(asString(r["title"]), 22), Type: "高频群聊", Kind: "conv", ConvLID: cid, Expandable: true,
					Properties: map[string]string{"群名称": asString(r["title"])},
				})
				b.addEdge(focusNodeID, gid, "流转于群聊", 1, nil)
			}
		}
	}

	return GraphExplorerResp{
		View:      "ego",
		Nodes:     b.nodes,
		Edges:     b.edges,
		ElapsedMs: time.Since(t0).Milliseconds(),
	}, nil
}

// buildGraphEdgeDetail queries the concrete shared conversations and dialogue episodes behind a
// graph relationship (`person ↔ person` or `person ↔ conv`) so the UI can expand the conversation
// list inline and penetrate straight into the original chat message.
func buildGraphEdgeDetail(
	ctx context.Context,
	client graphQueryer,
	ds DataSource,
	req GraphEdgeDetailReq,
) (GraphEdgeDetailResp, error) {
	t0 := time.Now()
	srcID := strings.TrimSpace(req.SourceID)
	dstID := strings.TrimSpace(req.TargetID)
	limit := req.Limit
	if limit <= 0 || limit > 60 {
		limit = 30
	}

	resp := GraphEdgeDetailResp{
		SourceID:      srcID,
		TargetID:      dstID,
		Conversations: []GraphEdgeConversation{},
	}
	srcKind, srcRaw, okS := strings.Cut(srcID, ":")
	dstKind, dstRaw, okD := strings.Cut(dstID, ":")
	if !okS || !okD || srcRaw == "" || dstRaw == "" {
		resp.ElapsedMs = time.Since(t0).Milliseconds()
		return resp, nil
	}

	hydrateSnippet := func(rawSnippet, cid, msgLID string) string {
		s := strings.TrimSpace(rawSnippet)
		if s == "" && ds != nil && cid != "" && msgLID != "" {
			if cInt, err1 := strconv.ParseInt(cid, 10, 64); err1 == nil {
				if mInt, err2 := strconv.ParseInt(msgLID, 10, 64); err2 == nil {
					_, _, sn, _ := ds.LookupSnippet(cInt, mInt)
					s = strings.TrimSpace(sn)
				}
			}
		}
		return shortNodeLabel(strings.ReplaceAll(s, "\n", " "), 96)
	}

	switch {
	case srcKind == "person" && dstKind == "person":
		if srcRaw == dstRaw {
			resp.ElapsedMs = time.Since(t0).Milliseconds()
			return resp, nil
		}
		params := map[string]any{"a": srcRaw, "b": dstRaw, "lim": limit}

		type convAgg struct {
			conv   GraphEdgeConversation
			lastTS int64
		}
		var (
			wg           sync.WaitGroup
			mu           sync.Mutex
			convAggs     []convAgg
			epByConv     = make(map[string][]GraphEdgeEpisode, 24)
			mentionCount int
			replyCount   int
			firstErr     error
		)

		// 1. All shared conversations (DM + Group) with exact episode counts and latest timestamp.
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr, err := client.Query(ctx, `
				MATCH (a:Person {uid: $a})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(b:Person {uid: $b})
				MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
				WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, '') IN ['dm', 'group']
				RETURN c.conv_id AS cid, COALESCE(c.title, '') AS title, COALESCE(c.category, '') AS cat,
				       count(DISTINCT e) AS ep_cnt, max(COALESCE(e.end_ts, e.start_ts, 0)) AS last_ts
				ORDER BY ep_cnt DESC, last_ts DESC
				LIMIT $lim
			`, params)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			local := make([]convAgg, 0, len(qr.Rows))
			for _, r := range qr.Rows {
				cid := strings.TrimSpace(asString(r["cid"]))
				if cid == "" {
					continue
				}
				cat := strings.ToLower(strings.TrimSpace(asString(r["cat"])))
				if cat != "dm" {
					cat = "group"
				}
				title := strings.TrimSpace(asString(r["title"]))
				if title == "" {
					if cat == "dm" {
						title = "私聊会话"
					} else {
						title = "群聊 " + cid
					}
				}
				lastTS := asInt64(r["last_ts"])
				local = append(local, convAgg{
					lastTS: lastTS,
					conv: GraphEdgeConversation{
						ConvLID:      cid,
						ConvTitle:    title,
						Category:     cat,
						EpisodeCount: int(asInt64(r["ep_cnt"])),
						LastTimeText: FormatUnixBeijing(lastTS),
					},
				})
			}
			mu.Lock()
			convAggs = local
			mu.Unlock()
		}()

		// 2. Concrete recent shared episodes (for preview snippets & direct message jump).
		wg.Add(1)
		go func() {
			defer wg.Done()
			qr, err := client.Query(ctx, `
				MATCH (a:Person {uid: $a})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(b:Person {uid: $b})
				MATCH (e)-[:IN_CONVERSATION]->(c:Conversation)
				WHERE NOT COALESCE(c.is_bot, false) AND COALESCE(c.category, '') IN ['dm', 'group']
				RETURN e.ep_id AS ep_id, c.conv_id AS cid,
				       COALESCE(e.first_msg_lid, '') AS msg_lid,
				       COALESCE(e.start_ts, 0) AS start_ts,
				       COALESCE(e.msg_count, 0) AS msg_cnt,
				       COALESCE(e.snippet, '') AS snippet
				ORDER BY start_ts DESC
				LIMIT 120
			`, params)
			if err != nil || qr == nil {
				return
			}
			grouped := make(map[string][]GraphEdgeEpisode, 24)
			seenEp := make(map[string]struct{}, len(qr.Rows))
			for _, r := range qr.Rows {
				epID := strings.TrimSpace(asString(r["ep_id"]))
				cid := strings.TrimSpace(asString(r["cid"]))
				if cid == "" {
					continue
				}
				if epID != "" {
					if _, dup := seenEp[epID]; dup {
						continue
					}
					seenEp[epID] = struct{}{}
				}
				if len(grouped[cid]) >= 6 {
					continue
				}
				msgLID := strings.TrimSpace(asString(r["msg_lid"]))
				ts := asInt64(r["start_ts"])
				grouped[cid] = append(grouped[cid], GraphEdgeEpisode{
					EpisodeID: epID,
					ConvLID:   cid,
					MsgLID:    msgLID,
					TimeText:  FormatUnixBeijing(ts),
					MsgCount:  int(asInt64(r["msg_cnt"])),
					Snippet:   hydrateSnippet(asString(r["snippet"]), cid, msgLID),
				})
			}
			mu.Lock()
			epByConv = grouped
			mu.Unlock()
		}()

		// 3. Bidirectional @mention & reply counts between the pair.
		wg.Add(1)
		go func() {
			defer wg.Done()
			if qr, err := client.Query(ctx, `
				MATCH (a:Person {uid: $a})-[r:MENTIONED]-(b:Person {uid: $b})
				RETURN count(r) AS cnt
			`, params); err == nil && len(qr.Rows) > 0 {
				mu.Lock()
				mentionCount = int(asInt64(qr.Rows[0]["cnt"]))
				mu.Unlock()
			}
			if qr, err := client.Query(ctx, `
				MATCH (a:Person {uid: $a})-[r:REPLIED_TO]-(b:Person {uid: $b})
				RETURN count(r) AS cnt
			`, params); err == nil && len(qr.Rows) > 0 {
				mu.Lock()
				replyCount = int(asInt64(qr.Rows[0]["cnt"]))
				mu.Unlock()
			}
		}()

		wg.Wait()
		if firstErr != nil {
			return GraphEdgeDetailResp{}, firstErr
		}

		// Pin DM conversation first, then sort groups by episode count desc, latest timestamp desc.
		sort.Slice(convAggs, func(i, j int) bool {
			di := convAggs[i].conv.Category == "dm"
			dj := convAggs[j].conv.Category == "dm"
			if di != dj {
				return di
			}
			if convAggs[i].conv.EpisodeCount != convAggs[j].conv.EpisodeCount {
				return convAggs[i].conv.EpisodeCount > convAggs[j].conv.EpisodeCount
			}
			return convAggs[i].lastTS > convAggs[j].lastTS
		})

		// Backfill sample episodes for any shared group starved out of the global top-120 query.
		missingCIDs := make([]string, 0, len(convAggs))
		for _, agg := range convAggs {
			if len(epByConv[agg.conv.ConvLID]) == 0 {
				missingCIDs = append(missingCIDs, agg.conv.ConvLID)
			}
		}
		if len(missingCIDs) > 0 {
			for _, cid := range missingCIDs {
				if qr, err := client.Query(ctx, `
					MATCH (a:Person {uid: $a})-[:PARTICIPATED_IN]->(e:Episode)<-[:PARTICIPATED_IN]-(b:Person {uid: $b})
					MATCH (e)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})
					RETURN e.ep_id AS ep_id, COALESCE(e.first_msg_lid, '') AS msg_lid,
					       COALESCE(e.start_ts, 0) AS start_ts, COALESCE(e.msg_count, 0) AS msg_cnt,
					       COALESCE(e.snippet, '') AS snippet
					ORDER BY start_ts DESC
					LIMIT 3
				`, map[string]any{"a": srcRaw, "b": dstRaw, "cid": cid}); err == nil && qr != nil {
					for _, r := range qr.Rows {
						msgLID := strings.TrimSpace(asString(r["msg_lid"]))
						ts := asInt64(r["start_ts"])
						epByConv[cid] = append(epByConv[cid], GraphEdgeEpisode{
							EpisodeID: strings.TrimSpace(asString(r["ep_id"])),
							ConvLID:   cid,
							MsgLID:    msgLID,
							TimeText:  FormatUnixBeijing(ts),
							MsgCount:  int(asInt64(r["msg_cnt"])),
							Snippet:   hydrateSnippet(asString(r["snippet"]), cid, msgLID),
						})
					}
				}
			}
		}

		totalEps := 0
		out := make([]GraphEdgeConversation, 0, len(convAggs))
		for _, agg := range convAggs {
			c := agg.conv
			totalEps += c.EpisodeCount
			if eps := epByConv[c.ConvLID]; len(eps) > 0 {
				c.Episodes = eps
				c.LatestMsgLID = eps[0].MsgLID
				c.SampleSnippet = eps[0].Snippet
			}
			out = append(out, c)
		}

		resp.TotalConversations = len(out)
		resp.TotalEpisodes = totalEps
		resp.MentionCount = mentionCount
		resp.ReplyCount = replyCount
		resp.Conversations = out

	case (srcKind == "person" && dstKind == "conv") || (srcKind == "conv" && dstKind == "person"):
		uid, cid := srcRaw, dstRaw
		if srcKind == "conv" {
			uid, cid = dstRaw, srcRaw
		}
		params := map[string]any{"uid": uid, "cid": cid}

		var convTitle, convCat string
		var totalEps int
		var lastTS int64
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})
			RETURN COALESCE(c.title, '') AS title, COALESCE(c.category, 'group') AS cat,
			       count(DISTINCT e) AS ep_cnt, max(COALESCE(e.end_ts, e.start_ts, 0)) AS last_ts
		`, params); err != nil {
			return GraphEdgeDetailResp{}, err
		} else if len(qr.Rows) > 0 {
			convTitle = strings.TrimSpace(asString(qr.Rows[0]["title"]))
			convCat = strings.ToLower(strings.TrimSpace(asString(qr.Rows[0]["cat"])))
			totalEps = int(asInt64(qr.Rows[0]["ep_cnt"]))
			lastTS = asInt64(qr.Rows[0]["last_ts"])
		}
		if convTitle == "" {
			convTitle = "会话 " + cid
		}
		if convCat != "dm" {
			convCat = "group"
		}

		eps := make([]GraphEdgeEpisode, 0, 16)
		if qr, err := client.Query(ctx, `
			MATCH (p:Person {uid: $uid})-[:PARTICIPATED_IN]->(e:Episode)-[:IN_CONVERSATION]->(c:Conversation {conv_id: $cid})
			RETURN e.ep_id AS ep_id, COALESCE(e.first_msg_lid, '') AS msg_lid,
			       COALESCE(e.start_ts, 0) AS start_ts, COALESCE(e.msg_count, 0) AS msg_cnt,
			       COALESCE(e.snippet, '') AS snippet
			ORDER BY start_ts DESC
			LIMIT 20
		`, params); err == nil && qr != nil {
			for _, r := range qr.Rows {
				msgLID := strings.TrimSpace(asString(r["msg_lid"]))
				ts := asInt64(r["start_ts"])
				eps = append(eps, GraphEdgeEpisode{
					EpisodeID: strings.TrimSpace(asString(r["ep_id"])),
					ConvLID:   cid,
					MsgLID:    msgLID,
					TimeText:  FormatUnixBeijing(ts),
					MsgCount:  int(asInt64(r["msg_cnt"])),
					Snippet:   hydrateSnippet(asString(r["snippet"]), cid, msgLID),
				})
			}
		}

		convItem := GraphEdgeConversation{
			ConvLID:      cid,
			ConvTitle:    convTitle,
			Category:     convCat,
			EpisodeCount: totalEps,
			LastTimeText: FormatUnixBeijing(lastTS),
			Episodes:     eps,
		}
		if len(eps) > 0 {
			convItem.LatestMsgLID = eps[0].MsgLID
			convItem.SampleSnippet = eps[0].Snippet
		}
		resp.TotalConversations = 1
		resp.TotalEpisodes = totalEps
		resp.Conversations = []GraphEdgeConversation{convItem}
	}

	resp.ElapsedMs = time.Since(t0).Milliseconds()
	return resp, nil
}
