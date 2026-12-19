package kg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	kgSchemaVersion      = 2
	relateMaxResponseMem = 128 << 20 // 128 MiB ceiling (paged pulls stay well below 20 MiB)
)

// graphQueryer is the narrow Cypher query + checkpoint seam satisfied by *relateClient
// and in-memory test stand-ins.
type graphQueryer interface {
	Query(ctx context.Context, statement string, params map[string]any) (*queryResult, error)
	Checkpoint(ctx context.Context) error
}

// syncWatermark is the canonical persisted SyncMeta {key: 'watermark'} state.
type syncWatermark struct {
	LastLID      int64
	LastSyncUnix int64
	CacheDigest  string
	SelfUID      string
	UserPaused   bool
}

func readSyncWatermark(ctx context.Context, q graphQueryer) (syncWatermark, bool) {
	if q == nil {
		return syncWatermark{}, false
	}
	qr, err := q.Query(ctx, `
		MATCH (m:SyncMeta {key: 'watermark'})
		RETURN CASE
		         WHEN COALESCE(m.last_lid_str, '') <> '' THEN m.last_lid_str
		         WHEN m.last_lid IS NOT NULL THEN toString(m.last_lid)
		         ELSE '0'
		       END AS last_lid,
		       COALESCE(m.last_sync_unix, 0) AS last_sync_unix,
		       COALESCE(m.cache_digest, '') AS cache_digest,
		       COALESCE(m.self_uid, '') AS self_uid,
		       COALESCE(m.user_paused, false) AS user_paused
	`, nil)
	if err != nil || qr == nil || len(qr.Rows) == 0 {
		return syncWatermark{}, false
	}
	r := qr.Rows[0]
	return syncWatermark{
		LastLID:      asInt64(r["last_lid"]),
		LastSyncUnix: asInt64(r["last_sync_unix"]),
		CacheDigest:  strings.TrimSpace(asString(r["cache_digest"])),
		SelfUID:      strings.TrimSpace(asString(r["self_uid"])),
		UserPaused:   asBool(r["user_paused"]),
	}, true
}

func markSyncUserPaused(ctx context.Context, q graphQueryer) {
	if q == nil {
		return
	}
	_, _ = q.Query(ctx, `
		MERGE (m:SyncMeta {key: 'watermark'})
		SET m.user_paused = true
	`, nil)
	_ = q.Checkpoint(ctx)
}

// relateClient speaks RelateDB v1.7's loopback HTTP Query API v2.
type relateClient struct {
	baseURL string
	user    string
	pass    string
	http    *http.Client
}

// newRelateClient creates a loopback RelateDB HTTP Query API v2 client.
// DisableKeepAlives is intentionally true because relate-http emits `Connection: close` on every response.
func newRelateClient(baseURL, user, pass string) *relateClient {
	return &relateClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		user:    user,
		pass:    pass,
		http: &http.Client{
			Timeout: 90 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
			},
		},
	}
}

type queryRequest struct {
	Statement  string         `json:"statement"`
	Parameters map[string]any `json:"parameters,omitempty"`
}

type queryResponse struct {
	Data struct {
		Fields []string `json:"fields"`
		Values [][]any  `json:"values"`
	} `json:"data"`
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// queryResult holds named rows decoded from a RelateDB Query API v2 response.
type queryResult struct {
	Fields []string
	Rows   []map[string]any
}

// Query executes a parameterized Cypher statement against the `neo4j` database.
func (c *relateClient) Query(ctx context.Context, statement string, params map[string]any) (*queryResult, error) {
	if c == nil || c.baseURL == "" {
		return nil, errors.New("本地索引服务未连接")
	}
	payload := queryRequest{
		Statement:  statement,
		Parameters: params,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/db/neo4j/query/v2", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.user != "" || c.pass != "" {
		req.SetBasicAuth(c.user, c.pass)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, relateMaxResponseMem))
	if err != nil {
		return nil, err
	}

	var qr queryResponse
	if err := json.Unmarshal(raw, &qr); err != nil {
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("索引服务响应异常 (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		return nil, fmt.Errorf("解析索引服务响应失败: %w", err)
	}
	if len(qr.Errors) > 0 {
		e := qr.Errors[0]
		return nil, fmt.Errorf("索引查询失败 [%s]: %s", e.Code, e.Message)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("索引服务响应异常 (%d)", resp.StatusCode)
	}

	rows := make([]map[string]any, 0, len(qr.Data.Values))
	for _, vals := range qr.Data.Values {
		row := make(map[string]any, len(qr.Data.Fields))
		for i, field := range qr.Data.Fields {
			if i < len(vals) {
				row[field] = vals[i]
			}
		}
		rows = append(rows, row)
	}
	return &queryResult{
		Fields: qr.Data.Fields,
		Rows:   rows,
	}, nil
}

// Checkpoint flushes WAL entries into the Parquet snapshot cleanly.
func (c *relateClient) Checkpoint(ctx context.Context) error {
	_, err := c.Query(ctx, "CALL db.checkpoint()", nil)
	return err
}

// ErrIndexMismatch signals that the existing RelateDB vector indexes were created with a different dimension or embedding model.
var ErrIndexMismatch = errors.New("vector index mismatch")

type schemaMeta struct {
	IndexedSpec    string
	Mismatch       bool
	MismatchReason string
}

// effectiveEmbedIdentity returns the canonical embedding space identifier (mode, model, dim, spec).
// Keeping local mode decoupled from cfg.Model prevents remote model names from leaking into local caches or schema checks.
func effectiveEmbedIdentity(cfg Config) (mode, model string, dim int, spec string) {
	mode = strings.ToLower(strings.TrimSpace(cfg.EmbedMode))
	if mode != "local" {
		mode = "remote"
	}
	dim = cfg.Dimensions
	if dim <= 0 {
		dim = 512
	}
	if mode == "local" {
		model = "WeMM-Embedding-Omni-0.9B-GGUF"
	} else {
		model = strings.TrimSpace(cfg.Model)
		if model == "" {
			model = "WeMM-Embedding-Omni-3B"
		}
	}
	spec = fmt.Sprintf("%s:%s:%d", mode, model, dim)
	return mode, model, dim, spec
}

// EnsureSchema installs idempotent v2 constraints, range indexes, fulltext indexes,
// and FLOAT16 cosine vector indexes (with pre-filter WITH properties) for WeMemo,
// and verifies vector dimension + embedding-model compatibility against any existing data.
func (c *relateClient) EnsureSchema(ctx context.Context, cfg Config) (schemaMeta, error) {
	return ensureSchema(ctx, c, cfg)
}

func ensureSchema(ctx context.Context, c graphQueryer, cfg Config) (schemaMeta, error) {
	curMode, curModel, dim, curSpec := effectiveEmbedIdentity(cfg)

	var (
		prevDim  int
		prevSpec string
		hasData  bool
	)
	if qr, err := c.Query(ctx, "MATCH (m:SyncMeta {key: 'schema'}) RETURN m.dimensions AS dim, COALESCE(m.embed_spec, '') AS spec", nil); err == nil && len(qr.Rows) > 0 {
		prevDim = asInt(qr.Rows[0]["dim"])
		prevSpec = strings.TrimSpace(asString(qr.Rows[0]["spec"]))
	}
	if wm, ok := readSyncWatermark(ctx, c); ok {
		hasData = wm.LastLID > 0
	}

	if prevDim > 0 && prevDim != dim {
		reason := "当前已有索引与新的精度设置不兼容，请先清空数据后重新构建"
		return schemaMeta{
			IndexedSpec:    prevSpec,
			Mismatch:       true,
			MismatchReason: reason,
		}, fmt.Errorf("%w: %s", ErrIndexMismatch, reason)
	}

	// Same dimension, but check if existing data was embedded by a different model/mode.
	if prevDim == dim && hasData && prevSpec != "" && prevSpec != curSpec {
		reason := "当前已有索引与新的模型设置不兼容，已暂停混合更新，请先清空数据后重新构建"
		return schemaMeta{
			IndexedSpec:    prevSpec,
			Mismatch:       true,
			MismatchReason: reason,
		}, nil
	}

	ddls := []string{
		"CREATE CONSTRAINT dept_id_uniq IF NOT EXISTS FOR (d:Department) REQUIRE d.dept_id IS UNIQUE",
		"CREATE CONSTRAINT person_uid_uniq IF NOT EXISTS FOR (p:Person) REQUIRE p.uid IS UNIQUE",
		"CREATE CONSTRAINT conv_id_uniq IF NOT EXISTS FOR (c:Conversation) REQUIRE c.conv_id IS UNIQUE",
		"CREATE CONSTRAINT ep_id_uniq IF NOT EXISTS FOR (e:Episode) REQUIRE e.ep_id IS UNIQUE",
		"CREATE CONSTRAINT asset_id_uniq IF NOT EXISTS FOR (a:Asset) REQUIRE a.asset_id IS UNIQUE",
		"CREATE CONSTRAINT doc_unit_id_uniq IF NOT EXISTS FOR (u:DocUnit) REQUIRE u.unit_id IS UNIQUE",
		"CREATE CONSTRAINT sync_meta_uniq IF NOT EXISTS FOR (m:SyncMeta) REQUIRE m.key IS UNIQUE",
		"CREATE RANGE INDEX dept_l2_idx IF NOT EXISTS FOR (d:Department) ON (d.l2_name)",
		"CREATE RANGE INDEX person_name_idx IF NOT EXISTS FOR (p:Person) ON (p.name)",
		"CREATE RANGE INDEX person_l2_idx IF NOT EXISTS FOR (p:Person) ON (p.l2_dept)",
		"CREATE RANGE INDEX conv_title_idx IF NOT EXISTS FOR (c:Conversation) ON (c.title)",
		"CREATE RANGE INDEX conv_bot_idx IF NOT EXISTS FOR (c:Conversation) ON (c.is_bot)",
		"CREATE RANGE INDEX ep_conv_idx IF NOT EXISTS FOR (e:Episode) ON (e.conv_id)",
		"CREATE RANGE INDEX ep_ym_idx IF NOT EXISTS FOR (e:Episode) ON (e.ym)",
		"CREATE RANGE INDEX ep_mod_idx IF NOT EXISTS FOR (e:Episode) ON (e.modality)",
		"CREATE RANGE INDEX ep_self_idx IF NOT EXISTS FOR (e:Episode) ON (e.has_self)",
		"CREATE RANGE INDEX ep_ts_idx IF NOT EXISTS FOR (e:Episode) ON (e.end_ts)",
		"CREATE RANGE INDEX asset_md5_idx IF NOT EXISTS FOR (a:Asset) ON (a.md5)",
		"CREATE RANGE INDEX asset_mod_idx IF NOT EXISTS FOR (a:Asset) ON (a.modality)",
		"CREATE RANGE INDEX asset_stem_idx IF NOT EXISTS FOR (a:Asset) ON (a.stem)",
		"CREATE RANGE INDEX asset_ym_idx IF NOT EXISTS FOR (a:Asset) ON (a.ym)",
		"CREATE RANGE INDEX doc_unit_asset_idx IF NOT EXISTS FOR (u:DocUnit) ON (u.asset_id)",
		"CREATE RANGE INDEX doc_unit_ym_idx IF NOT EXISTS FOR (u:DocUnit) ON (u.ym)",
		"CREATE FULLTEXT INDEX ep_ft_idx IF NOT EXISTS FOR (e:Episode) ON EACH [e.lexical_text] OPTIONS {indexConfig: {`fulltext.analyzer`: 'standard-folding'}}",
		"CREATE FULLTEXT INDEX asset_ft_idx IF NOT EXISTS FOR (a:Asset) ON EACH [a.lexical_text] OPTIONS {indexConfig: {`fulltext.analyzer`: 'standard-folding'}}",
		"CREATE FULLTEXT INDEX doc_ft_idx IF NOT EXISTS FOR (u:DocUnit) ON EACH [u.lexical_text] OPTIONS {indexConfig: {`fulltext.analyzer`: 'standard-folding'}}",
		fmt.Sprintf("CREATE VECTOR INDEX ep_vec_idx IF NOT EXISTS FOR (e:Episode) ON (e.embedding) WITH [e.conv_id, e.modality, e.ym, e.has_self] OPTIONS {indexConfig: {`vector.dimensions`: %d, `vector.similarity_function`: 'cosine'}}", dim),
		fmt.Sprintf("CREATE VECTOR INDEX asset_vec_idx IF NOT EXISTS FOR (a:Asset) ON (a.embedding) WITH [a.conv_id, a.modality, a.ym] OPTIONS {indexConfig: {`vector.dimensions`: %d, `vector.similarity_function`: 'cosine'}}", dim),
		fmt.Sprintf("CREATE VECTOR INDEX doc_vec_idx IF NOT EXISTS FOR (u:DocUnit) ON (u.embedding) WITH [u.conv_id, u.unit_kind, u.ym] OPTIONS {indexConfig: {`vector.dimensions`: %d, `vector.similarity_function`: 'cosine'}}", dim),
	}
	for _, ddl := range ddls {
		if _, err := c.Query(ctx, ddl, nil); err != nil {
			return schemaMeta{}, fmt.Errorf("KG schema DDL 失败 (%s): %w", ddl, err)
		}
	}
	_, _ = c.Query(ctx, "MERGE (m:SyncMeta {key: 'schema'}) SET m.dimensions = $dim, m.schema_version = $ver, m.embed_mode = $mode, m.embed_model = $model, m.embed_spec = $spec", map[string]any{
		"dim":   dim,
		"ver":   kgSchemaVersion,
		"mode":  curMode,
		"model": curModel,
		"spec":  curSpec,
	})
	return schemaMeta{IndexedSpec: curSpec}, nil
}

// RelateDB follows Neo4j's vector similarity convention: `score = (1 + cos) / 2` in [0, 1].
// Always convert explicitly when comparing with raw cosine thresholds calibrated on L2-normalized vectors.
func relateSimToCos(sim float64) float64 {
	return 2.0*sim - 1.0
}

func cosToRelateSim(cos float64) float64 {
	return (1.0 + cos) * 0.5
}

// Helper conversions for JSON-decoded Cypher values.
func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
		return 0
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	default:
		return 0
	}
}

func asInt(v any) int {
	return int(asInt64(v))
}

func asFloat64(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int64:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

func asStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s := strings.TrimSpace(asString(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
