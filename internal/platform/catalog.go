package platform

// Canonical database names across WeCom / Xingyun layouts, mirrors, and offline bundles.
const (
	DBInfo              = "info"
	DBSession           = "session"
	DBCollection        = "collection"
	DBCorpApp           = "corpapp"
	DBQyDisk            = "qydisk"
	DBFileMapping       = "file_mapping"
	DBLocalStorageIndex = "local_storage_index"
	DBWeDriveLocal      = "wedrive_local"
	DBSaasCalendar      = "saas_calendar"
	DBCalendar          = "calendar"
	DBSessionFTS        = "session_fts"
)

// DBDescriptor describes one canonical WeCom database entry and its resolved filesystem path.
type DBDescriptor struct {
	Name     string
	Path     string
	Required bool
}

var canonicalDBOrder = []string{
	DBInfo,
	DBSession,
	DBCollection,
	DBCorpApp,
	DBQyDisk,
	DBFileMapping,
	DBLocalStorageIndex,
	DBWeDriveLocal,
	DBSaasCalendar,
	DBCalendar,
	DBSessionFTS,
}

// CanonicalDBNames returns a fresh slice of all 11 canonical WeCom database names in standard order.
func CanonicalDBNames() []string {
	out := make([]string, len(canonicalDBOrder))
	copy(out, canonicalDBOrder)
	return out
}

// IsRequiredDB reports whether name is required for core readable chat browsing.
func IsRequiredDB(name string) bool {
	return name == DBInfo || name == DBSession
}

// DBDescriptors returns all 11 canonical database descriptors populated from the discovered layout.
func (l *WeComLayout) DBDescriptors() []DBDescriptor {
	if l == nil {
		return nil
	}
	return []DBDescriptor{
		{Name: DBInfo, Path: l.InfoDB, Required: true},
		{Name: DBSession, Path: l.SessionDB, Required: true},
		{Name: DBCollection, Path: l.CollectionDB},
		{Name: DBCorpApp, Path: l.CorpAppDB},
		{Name: DBQyDisk, Path: l.QyDiskDB},
		{Name: DBFileMapping, Path: l.FileMappingDB},
		{Name: DBLocalStorageIndex, Path: l.LocalStorageIndexDB},
		{Name: DBWeDriveLocal, Path: l.WeDriveLocalDB},
		{Name: DBSaasCalendar, Path: l.SaasCalendarDB},
		{Name: DBCalendar, Path: l.CalendarDB},
		{Name: DBSessionFTS, Path: l.SessionFTSDB},
	}
}

// CandidateDBPaths returns deduplicated database paths across the primary profile and all sibling candidate profiles.
func (l *WeComLayout) CandidateDBPaths() []string {
	if l == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, 16)
	add := func(p string) {
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, d := range l.DBDescriptors() {
		add(d.Path)
	}
	for _, cand := range l.CandidateProfiles {
		add(cand.InfoDB)
		add(cand.SessionDB)
		if cand.Selected || cand.Dir == "" {
			continue
		}
		if alt, err := DiscoverWeComLayout(cand.Dir); err == nil && alt != nil {
			for _, d := range alt.DBDescriptors() {
				add(d.Path)
			}
		}
	}
	return out
}
