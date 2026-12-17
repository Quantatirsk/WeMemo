package engine

import (
	"database/sql"
	"errors"
	"sort"
	"strings"

	"wememo/internal/mirror"
	"wememo/internal/protobuf"
)

// GetHotContacts returns frequent colleagues from SessionFTS.db (FTS5_HOT_USER2_content)
// hydrated via Session.db USER, falling back to most-active DM peers from Info.db.
func (e *Engine) GetHotContacts(limit int) []ContactItem {
	if limit <= 0 {
		limit = 50
	}
	if limit > 400 {
		limit = 400
	}

	st := e.snapshot()
	sessDB := e.mgr.DB(mirror.DBSession)
	ftsDB := e.mgr.DB(mirror.DBSessionFTS)

	var hotUIDs []int64
	if ftsDB != nil && tableExists(ftsDB, "FTS5_HOT_USER2_content") {
		rows, err := ftsDB.Query(`SELECT id FROM FTS5_HOT_USER2_content LIMIT ?`, limit+10)
		if err == nil {
			for rows.Next() {
				var uid int64
				if err := rows.Scan(&uid); err == nil && uid > 0 && uid != st.selfUID {
					hotUIDs = append(hotUIDs, uid)
					if len(hotUIDs) >= limit {
						break
					}
				}
			}
			rows.Close()
		}
	}

	if len(hotUIDs) == 0 {
		// Fallback: most active DM peers from Info.db conversations
		dms := make([]*convIndex, 0, 128)
		for _, idx := range st.convList {
			c := idx.summary
			if c.Category == "dm" && idx.peerUID > 0 && idx.peerUID != st.selfUID && !c.IsExited {
				dms = append(dms, idx)
			}
		}
		sort.Slice(dms, func(i, j int) bool {
			if dms[i].summary.MessageCount != dms[j].summary.MessageCount {
				return dms[i].summary.MessageCount > dms[j].summary.MessageCount
			}
			return dms[i].summary.SortTime > dms[j].summary.SortTime
		})
		for _, dm := range dms {
			hotUIDs = append(hotUIDs, dm.peerUID)
			if len(hotUIDs) >= limit {
				break
			}
		}
	}

	if len(hotUIDs) == 0 {
		return []ContactItem{}
	}

	// Hydrate from Session.db USER when available
	byUID := e.fetchContactsByUIDs(sessDB, st, hotUIDs)
	out := make([]ContactItem, 0, len(hotUIDs))
	for _, uid := range hotUIDs {
		if item, ok := byUID[uid]; ok {
			out = append(out, item)
		} else if name := st.userNames[uid]; name != "" {
			out = append(out, e.contactFromCache(st, uid))
		}
	}
	return out
}

// GetOrgChildren lazy-loads child departments and direct members under parentDeptID
// (pass parentDeptID == "" or "0" to fetch enterprise root departments).
func (e *Engine) GetOrgChildren(parentDeptID string) OrgChildrenResp {
	parentID := parseID(parentDeptID)
	out := OrgChildrenResp{
		Breadcrumbs: []DeptNode{},
		Departments: []DeptNode{},
		Members:     []ContactItem{},
	}
	st := e.snapshot()
	sessDB := e.mgr.DB(mirror.DBSession)
	if sessDB == nil {
		return out
	}

	if parentID > 0 {
		if rec, ok := st.deptByRID[parentID]; ok {
			node := deptRecordToNode(rec, st)
			out.ParentDept = &node
			out.Breadcrumbs = buildDeptBreadcrumbs(parentID, st)
		}
	}

	if tableExists(sessDB, "DEPARTMENT") {
		whereDel := ""
		if columnExists(sessDB, "DEPARTMENT", "to_be_del") {
			whereDel = " AND COALESCE(to_be_del, 0) = 0"
		}
		rows, err := sessDB.Query(`
			SELECT RID, COALESCE(name, ''), COALESCE(parent_RID, 0), COALESCE(usercount, 0), COALESCE(haschild, 0), COALESCE(disporder, 0)
			FROM DEPARTMENT
			WHERE COALESCE(parent_RID, 0) = ?`+whereDel+`
			ORDER BY COALESCE(disporder, 0) ASC, RID ASC`,
			parentID,
		)
		if err == nil {
			for rows.Next() {
				var rec deptRecord
				var hasChild int
				if err := rows.Scan(&rec.RID, &rec.Name, &rec.ParentRID, &rec.UserCount, &hasChild, &rec.DispOrder); err != nil {
					continue
				}
				rec.Name = protobuf.StripInvisibles(rec.Name)
				rec.HasChild = hasChild != 0
				out.Departments = append(out.Departments, deptRecordToNode(rec, st))
			}
			rows.Close()
		}
	}

	if parentID > 0 && tableExists(sessDB, "MYHEAD") && tableExists(sessDB, "USER") {
		whereDel := ""
		if columnExists(sessDB, "MYHEAD", "to_be_del") {
			whereDel = " AND COALESCE(m.to_be_del, 0) = 0"
		}
		selAlias := userColExpr(sessDB, "u", "alias")
		selAcct := userColExpr(sessDB, "u", "acctid")
		selEmail := userColExpr(sessDB, "u", "email")
		selMobile := userColExpr(sessDB, "u", "mobile")
		selUserJob := userColExpr(sessDB, "u", "job")
		selHeadJob := "''"
		if columnExists(sessDB, "MYHEAD", "job") {
			selHeadJob = "COALESCE(m.job, '')"
		}
		orderExpr := "u.RID ASC"
		if columnExists(sessDB, "MYHEAD", "disp_order") {
			orderExpr = "COALESCE(m.disp_order, 0) ASC, u.RID ASC"
		}

		q := `SELECT u.RID, COALESCE(u.name, ''), ` + selAlias + `, ` + selAcct + `, ` + selHeadJob + `, ` + selUserJob + `, ` + selEmail + `, ` + selMobile + `
			FROM MYHEAD m
			JOIN USER u ON u.RID = m.UID
			WHERE m.departmentid = ?` + whereDel + `
			ORDER BY ` + orderExpr

		rows, err := sessDB.Query(q, parentID)
		if err == nil {
			deptPath := st.deptFullPath(parentID)
			deptShort := ""
			if rec, ok := st.deptByRID[parentID]; ok {
				deptShort = rec.Name
			}
			for rows.Next() {
				var uid int64
				var name, alias, acctID, headJob, userJob, email, mobile string
				if err := rows.Scan(&uid, &name, &alias, &acctID, &headJob, &userJob, &email, &mobile); err != nil {
					continue
				}
				job := protobuf.StripInvisibles(headJob)
				if job == "" {
					job = protobuf.StripInvisibles(userJob)
				}
				cleanName := protobuf.StripInvisibles(name)
				if cleanName == "" {
					cleanName = protobuf.StripInvisibles(alias)
				}
				out.Members = append(out.Members, ContactItem{
					UID:        formatID(uid),
					Name:       cleanName,
					AvatarURL:  e.userAvatarURL(st, uid),
					Alias:      protobuf.StripInvisibles(alias),
					AcctID:     strings.TrimSpace(acctID),
					Job:        job,
					Remark:     st.userRemarks[uid],
					WorkStatus: st.userWorkStatuses[uid],
					DeptShort:  deptShort,
					DeptPath:   deptPath,
					Email:      strings.TrimSpace(email),
					Mobile:     strings.TrimSpace(mobile),
					DMConvLID:  formatID(st.dmConvByPeerUID[uid]),
				})
			}
			rows.Close()
		}
	}

	return out
}

// SearchContacts searches both colleagues (USER + remarks) and departments (DEPARTMENT).
func (e *Engine) SearchContacts(query string, limit int) ContactSearchResp {
	out := ContactSearchResp{
		Users:       []ContactItem{},
		Departments: []DeptNode{},
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return out
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	st := e.snapshot()
	sessDB := e.mgr.DB(mirror.DBSession)
	if sessDB == nil {
		return out
	}
	likeArg := "%" + escapeLikePattern(strings.ToLower(q)) + "%"
	seenUID := make(map[int64]struct{}, limit)

	// 1. Search USER table
	if tableExists(sessDB, "USER") {
		selAlias := userColExpr(sessDB, "USER", "alias")
		selAcct := userColExpr(sessDB, "USER", "acctid")
		selJob := userColExpr(sessDB, "USER", "job")
		selEmail := userColExpr(sessDB, "USER", "email")
		selMobile := userColExpr(sessDB, "USER", "mobile")

		conds := []string{`LOWER(COALESCE(name, '')) LIKE ? ESCAPE '\'`}
		args := []any{likeArg}
		for _, col := range []string{"acctid", "alias", "email", "mobile", "phone", "job", "full", "head", "eng"} {
			if columnExists(sessDB, "USER", col) {
				conds = append(conds, `LOWER(COALESCE(`+col+`, '')) LIKE ? ESCAPE '\'`)
				args = append(args, likeArg)
			}
		}
		args = append(args, limit)

		sqlStr := `SELECT RID, COALESCE(name, ''), ` + selAlias + `, ` + selAcct + `, ` + selJob + `, ` + selEmail + `, ` + selMobile + `
			FROM USER
			WHERE ` + strings.Join(conds, " OR ") + `
			ORDER BY CASE WHEN LOWER(COALESCE(name, '')) = ? THEN 0 ELSE 1 END, RID ASC
			LIMIT ?`
		fullArgs := make([]any, 0, len(args)+1)
		fullArgs = append(fullArgs, args[:len(args)-1]...)
		fullArgs = append(fullArgs, strings.ToLower(q), limit)

		rows, err := sessDB.Query(sqlStr, fullArgs...)
		if err == nil {
			for rows.Next() {
				var uid int64
				var name, alias, acctID, job, email, mobile string
				if err := rows.Scan(&uid, &name, &alias, &acctID, &job, &email, &mobile); err != nil {
					continue
				}
				seenUID[uid] = struct{}{}
				out.Users = append(out.Users, e.buildContactItem(st, uid, name, alias, acctID, job, email, mobile))
			}
			rows.Close()
		}
	}

	// Include remark matches & pinyin initial/full-pinyin matches from memory if room remains
	qPinyin, isPinyinQ := normalizePinyinQuery(q)
	if isPinyinQ && len(qPinyin) >= 2 && len(out.Users) < limit {
		st.ensureUserPinyins()
	}
	if len(out.Users) < limit {
		qLower := strings.ToLower(q)
		var remarkUIDs []int64
		for uid, rem := range st.userRemarks {
			if _, dup := seenUID[uid]; dup {
				continue
			}
			matched := strings.Contains(strings.ToLower(rem), qLower)
			if !matched && isPinyinQ && len(qPinyin) >= 2 {
				if p := st.userRemarkPinyins[uid]; p != nil && p.match(qPinyin) != pinyinNoMatch {
					matched = true
				}
			}
			if matched {
				seenUID[uid] = struct{}{}
				remarkUIDs = append(remarkUIDs, uid)
				if len(remarkUIDs)+len(out.Users) >= limit {
					break
				}
			}
		}
		if len(remarkUIDs) > 0 {
			fetched := e.fetchContactsByUIDs(sessDB, st, remarkUIDs)
			for _, uid := range remarkUIDs {
				if item, ok := fetched[uid]; ok {
					out.Users = append(out.Users, item)
				} else {
					out.Users = append(out.Users, e.contactFromCache(st, uid))
				}
			}
		}
	}

	if isPinyinQ && len(qPinyin) >= 2 && len(out.Users) < limit {
		type pyUserHit struct {
			uid   int64
			kind  pinyinMatchKind
			hasDM bool
		}
		var hits []pyUserHit
		for uid, p := range st.userNamePinyins {
			if _, dup := seenUID[uid]; dup {
				continue
			}
			if mk := p.match(qPinyin); mk != pinyinNoMatch {
				hits = append(hits, pyUserHit{
					uid:   uid,
					kind:  mk,
					hasDM: st.dmConvByPeerUID[uid] > 0,
				})
			}
		}
		if len(hits) > 0 {
			sort.Slice(hits, func(i, j int) bool {
				if hits[i].kind != hits[j].kind {
					return hits[i].kind > hits[j].kind
				}
				if hits[i].hasDM != hits[j].hasDM {
					return hits[i].hasDM
				}
				return hits[i].uid < hits[j].uid
			})
			remCap := limit - len(out.Users)
			if len(hits) > remCap {
				hits = hits[:remCap]
			}
			pyUIDs := make([]int64, len(hits))
			for i, h := range hits {
				pyUIDs[i] = h.uid
				seenUID[h.uid] = struct{}{}
			}
			fetched := e.fetchContactsByUIDs(sessDB, st, pyUIDs)
			for _, uid := range pyUIDs {
				if item, ok := fetched[uid]; ok {
					out.Users = append(out.Users, item)
				} else {
					out.Users = append(out.Users, e.contactFromCache(st, uid))
				}
			}
		}
	}

	// 2. Search DEPARTMENT table
	if tableExists(sessDB, "DEPARTMENT") {
		whereDel := ""
		if columnExists(sessDB, "DEPARTMENT", "to_be_del") {
			whereDel = " AND COALESCE(to_be_del, 0) = 0"
		}
		rows, err := sessDB.Query(`
			SELECT RID, COALESCE(name, ''), COALESCE(parent_RID, 0), COALESCE(usercount, 0), COALESCE(haschild, 0), COALESCE(disporder, 0)
			FROM DEPARTMENT
			WHERE LOWER(COALESCE(name, '')) LIKE ? ESCAPE '\'`+whereDel+`
			ORDER BY COALESCE(usercount, 0) DESC, RID ASC
			LIMIT ?`,
			likeArg, limit,
		)
		if err == nil {
			for rows.Next() {
				var rec deptRecord
				var hasChild int
				if err := rows.Scan(&rec.RID, &rec.Name, &rec.ParentRID, &rec.UserCount, &hasChild, &rec.DispOrder); err != nil {
					continue
				}
				rec.Name = protobuf.StripInvisibles(rec.Name)
				rec.HasChild = hasChild != 0
				out.Departments = append(out.Departments, deptRecordToNode(rec, st))
			}
			rows.Close()
		}
	}

	return out
}

// GetUserProfile loads a full colleague profile from Session.db (USER + MYHEAD + DEPARTMENT + extras)
// enriched with DM conversation link, shared groups, and message statistics from Info.db.
func (e *Engine) GetUserProfile(uid string) (UserProfile, error) {
	return e.getUserProfileByID(parseID(uid))
}

func (e *Engine) getUserProfileByID(uid int64) (UserProfile, error) {
	if uid <= 0 {
		return UserProfile{}, errors.New("无效的用户 ID")
	}
	st := e.snapshot()
	sessDB := e.mgr.DB(mirror.DBSession)
	infoDB := e.mgr.DB(mirror.DBInfo)

	dmConvLID := st.dmConvByPeerUID[uid]
	prof := UserProfile{
		UID:          formatID(uid),
		Name:         st.resolveUserName(uid, ""),
		AvatarURL:    e.userAvatarURL(st, uid),
		Job:          st.userJobs[uid],
		Remark:       st.userRemarks[uid],
		DeptPaths:    []string{},
		DeptShort:    st.shortDeptForUser(uid),
		DMConvLID:    formatID(dmConvLID),
		SharedGroups: []ConvSummary{},
	}

	foundInSession := false
	if sessDB != nil && tableExists(sessDB, "USER") {
		selGender := userIntColExpr(sessDB, "USER", "gender")
		selEmail := userColExpr(sessDB, "USER", "email")
		selMobile := userColExpr(sessDB, "USER", "mobile")
		selPhone := userColExpr(sessDB, "USER", "phone")
		selJob := userColExpr(sessDB, "USER", "job")
		selAlias := userColExpr(sessDB, "USER", "alias")
		selAcct := userColExpr(sessDB, "USER", "acctid")
		selExtras := "NULL"
		if columnExists(sessDB, "USER", "extras") {
			selExtras = "extras"
		}

		var name, email, mobile, phone, job, alias, acctID string
		var gender int
		var extrasBlob []byte
		err := sessDB.QueryRow(`
			SELECT COALESCE(name, ''), `+selGender+`, `+selEmail+`, `+selMobile+`, `+selPhone+`, `+selJob+`, `+selAlias+`, `+selAcct+`, `+selExtras+`
			FROM USER WHERE RID = ?`, uid).
			Scan(&name, &gender, &email, &mobile, &phone, &job, &alias, &acctID, &extrasBlob)
		if err == nil {
			foundInSession = true
			if cn := protobuf.StripInvisibles(name); cn != "" {
				prof.Name = cn
			}
			prof.Alias = protobuf.StripInvisibles(alias)
			prof.AcctID = strings.TrimSpace(acctID)
			prof.Gender = gender
			prof.Email = strings.TrimSpace(email)
			prof.Mobile = strings.TrimSpace(mobile)
			prof.Phone = strings.TrimSpace(phone)
			prof.Job = protobuf.StripInvisibles(job)

			if len(extrasBlob) > 0 {
				ue := protobuf.DecodeUserExtras(extrasBlob)
				prof.WorkStatus = ue.WorkStatus
				if ue.Remark != "" {
					prof.Remark = ue.Remark
				}
				prof.CustomFields = ue.CustomFields
				if len(ue.DeptChain) > 0 && len(prof.DeptPaths) == 0 {
					var parts []string
					for _, node := range ue.DeptChain {
						if node.Name != "" {
							parts = append(parts, node.Name)
						}
					}
					if len(parts) > 0 {
						prof.DeptPaths = append(prof.DeptPaths, strings.Join(parts, " / "))
					}
				}
			}
		}

		// Load all department affiliations from MYHEAD
		if tableExists(sessDB, "MYHEAD") {
			whereDel := ""
			if columnExists(sessDB, "MYHEAD", "to_be_del") {
				whereDel = " AND COALESCE(to_be_del, 0) = 0"
			}
			rows, err := sessDB.Query(`SELECT departmentid FROM MYHEAD WHERE UID = ?`+whereDel, uid)
			if err == nil {
				var myheadPaths []string
				seenPath := make(map[string]struct{})
				for rows.Next() {
					var deptID int64
					if err := rows.Scan(&deptID); err == nil && deptID > 0 {
						fp := st.deptFullPath(deptID)
						if fp != "" {
							if _, dup := seenPath[fp]; !dup {
								seenPath[fp] = struct{}{}
								myheadPaths = append(myheadPaths, fp)
							}
						}
						if prof.DeptShort == "" {
							if rec, ok := st.deptByRID[deptID]; ok {
								prof.DeptShort = rec.Name
							}
						}
					}
				}
				rows.Close()
				if len(myheadPaths) > 0 {
					prof.DeptPaths = myheadPaths
				}
			}
		}
	}

	if !foundInSession && st.userNames[uid] == "" && dmConvLID == 0 && len(st.groupConvsByMember[uid]) == 0 {
		return UserProfile{}, errors.New("未找到该联系人信息")
	}

	// Shared groups sorted by most recently active
	if groupLIDs := st.groupConvsByMember[uid]; len(groupLIDs) > 0 {
		groups := make([]ConvSummary, 0, len(groupLIDs))
		for _, lid := range groupLIDs {
			if ci := st.convByLID[lid]; ci != nil {
				groups = append(groups, ci.summary)
			}
		}
		sort.Slice(groups, func(i, j int) bool {
			return groups[i].SortTime > groups[j].SortTime
		})
		prof.SharedGroups = groups
	}

	// Message statistics from Info.db
	if infoDB != nil && tableExists(infoDB, "MESSAGE") {
		var total, sent, received int
		var lastTS sql.NullInt64
		if dmConvLID > 0 {
			if ci := st.convByLID[dmConvLID]; ci != nil {
				_ = infoDB.QueryRow(`
					SELECT COUNT(*),
					       COALESCE(SUM(CASE WHEN sender_id = ? THEN 1 ELSE 0 END), 0),
					       COALESCE(SUM(CASE WHEN sender_id != ? THEN 1 ELSE 0 END), 0),
					       MAX(CASE WHEN send_time > ? AND send_time < ? THEN send_time ELSE 0 END)
					FROM MESSAGE
					WHERE conv_id = ? AND message_type = ?`,
					st.selfUID, st.selfUID, protobuf.MinValidTimestamp, protobuf.MaxValidTimestamp,
					ci.rid, ci.summary.ConvType,
				).Scan(&total, &sent, &received, &lastTS)
			}
		} else {
			_ = infoDB.QueryRow(`
				SELECT COUNT(*), MAX(CASE WHEN send_time > ? AND send_time < ? THEN send_time ELSE 0 END)
				FROM MESSAGE WHERE sender_id = ?`,
				protobuf.MinValidTimestamp, protobuf.MaxValidTimestamp, uid,
			).Scan(&total, &lastTS)
			if st.selfUID > 0 && uid == st.selfUID {
				sent = total
				received = 0
			} else {
				received = total
			}
		}
		stats := UserMessageStats{
			Total:    total,
			Sent:     sent,
			Received: received,
		}
		if lastTS.Valid && lastTS.Int64 > protobuf.MinValidTimestamp {
			stats.LastActive = lastTS.Int64
			stats.LastActiveText = protobuf.FormatTimestamp(lastTS.Int64)
		}
		prof.MessageStats = stats
	}

	return prof, nil
}

func (e *Engine) fetchContactsByUIDs(sessDB *sql.DB, st *engineState, uids []int64) map[int64]ContactItem {
	res := make(map[int64]ContactItem, len(uids))
	if sessDB == nil || len(uids) == 0 || !tableExists(sessDB, "USER") {
		return res
	}
	selAlias := userColExpr(sessDB, "USER", "alias")
	selAcct := userColExpr(sessDB, "USER", "acctid")
	selJob := userColExpr(sessDB, "USER", "job")
	selEmail := userColExpr(sessDB, "USER", "email")
	selMobile := userColExpr(sessDB, "USER", "mobile")

	ph := make([]string, len(uids))
	args := make([]any, len(uids))
	for i, u := range uids {
		ph[i] = "?"
		args[i] = u
	}

	q := `SELECT RID, COALESCE(name, ''), ` + selAlias + `, ` + selAcct + `, ` + selJob + `, ` + selEmail + `, ` + selMobile +
		` FROM USER WHERE RID IN (` + strings.Join(ph, ",") + `)`
	rows, err := sessDB.Query(q, args...)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var name, alias, acctID, job, email, mobile string
		if err := rows.Scan(&uid, &name, &alias, &acctID, &job, &email, &mobile); err != nil {
			continue
		}
		res[uid] = e.buildContactItem(st, uid, name, alias, acctID, job, email, mobile)
	}
	return res
}

func (e *Engine) buildContactItem(st *engineState, uid int64, name, alias, acctID, job, email, mobile string) ContactItem {
	cleanName := protobuf.StripInvisibles(name)
	if cleanName == "" {
		cleanName = protobuf.StripInvisibles(alias)
	}
	if cleanName == "" {
		cleanName = st.resolveUserName(uid, "")
	}
	deptID := st.userPrimaryDept[uid]
	return ContactItem{
		UID:        formatID(uid),
		Name:       cleanName,
		AvatarURL:  e.userAvatarURL(st, uid),
		Alias:      protobuf.StripInvisibles(alias),
		AcctID:     strings.TrimSpace(acctID),
		Job:        protobuf.StripInvisibles(job),
		Remark:     st.userRemarks[uid],
		WorkStatus: st.userWorkStatuses[uid],
		DeptShort:  st.shortDeptForUser(uid),
		DeptPath:   st.deptFullPath(deptID),
		Email:      strings.TrimSpace(email),
		Mobile:     strings.TrimSpace(mobile),
		DMConvLID:  formatID(st.dmConvByPeerUID[uid]),
	}
}

func (e *Engine) contactFromCache(st *engineState, uid int64) ContactItem {
	deptID := st.userPrimaryDept[uid]
	return ContactItem{
		UID:        formatID(uid),
		Name:       st.resolveUserName(uid, ""),
		AvatarURL:  e.userAvatarURL(st, uid),
		Job:        st.userJobs[uid],
		Remark:     st.userRemarks[uid],
		WorkStatus: st.userWorkStatuses[uid],
		DeptShort:  st.shortDeptForUser(uid),
		DeptPath:   st.deptFullPath(deptID),
		DMConvLID:  formatID(st.dmConvByPeerUID[uid]),
	}
}

func deptRecordToNode(rec deptRecord, st *engineState) DeptNode {
	return DeptNode{
		RID:       formatID(rec.RID),
		ParentRID: formatID(rec.ParentRID),
		Name:      rec.Name,
		FullPath:  st.deptFullPath(rec.RID),
		UserCount: rec.UserCount,
		HasChild:  rec.HasChild,
		DispOrder: rec.DispOrder,
	}
}

func buildDeptBreadcrumbs(deptID int64, st *engineState) []DeptNode {
	var chain []DeptNode
	visited := make(map[int64]struct{}, 12)
	cur := deptID
	for cur > 0 {
		if _, loop := visited[cur]; loop {
			break
		}
		visited[cur] = struct{}{}
		rec, ok := st.deptByRID[cur]
		if !ok {
			break
		}
		chain = append(chain, deptRecordToNode(rec, st))
		if rec.ParentRID == 0 || rec.ParentRID == cur {
			break
		}
		cur = rec.ParentRID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

func userColExpr(db *sql.DB, alias, col string) string {
	if columnExists(db, "USER", col) {
		return "COALESCE(" + alias + "." + col + ", '')"
	}
	return "''"
}

func userIntColExpr(db *sql.DB, alias, col string) string {
	if columnExists(db, "USER", col) {
		return "COALESCE(" + alias + "." + col + ", 0)"
	}
	return "0"
}
