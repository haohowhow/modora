package release

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"modora.local/server/internal/fetch"
	"modora.local/server/internal/jobs"
	"modora.local/server/internal/notify"
	"modora.local/server/internal/surge"
	"modora.local/server/internal/unattended"
)

const sensitiveMask = "••••••••"
const maxLocalModuleBytes = 2 * 1024 * 1024

func maskSensitiveModule(mod ModuleInstance) ModuleInstance {
	if len(mod.SensitiveArgs) == 0 || len(mod.CustomValues) == 0 {
		return mod
	}
	sens := make(map[string]bool, len(mod.SensitiveArgs))
	for _, name := range mod.SensitiveArgs {
		sens[name] = true
	}
	masked := make(map[string]string, len(mod.CustomValues))
	for k, v := range mod.CustomValues {
		if sens[k] && v != "" {
			masked[k] = sensitiveMask
		} else {
			masked[k] = v
		}
	}
	mod.CustomValues = masked
	return mod
}

type moduleMetadata struct {
	Name          string `json:"name"`
	Desc          string `json:"desc"`
	ArgumentsDesc string `json:"argumentsDesc"`
	System        string `json:"system"`
	Requirement   string `json:"requirement"`
}

type checkResultJSON struct {
	RiskFlags []string `json:"risk_flags"`
	Summary   string   `json:"summary"`
}

type moduleRow struct {
	ID                 string
	SourceID           string
	Alias              string
	Enabled            bool
	Revision           int
	ArchivedAt         string
	UpdatedAt          string
	SensitiveJSON      string
	Kind               string
	EncryptedURL       []byte
	Label              string
	AcceptedVersionID  string
	CandidateVersionID string
	CheckedAt          string
	SourceUpdatedAt    string
	AcceptedSHA        string
	AcceptedRawEnc     []byte
	AcceptedMetaJSON   string
	AcceptedArgsJSON   string
	CandidateSHA       string
	CandidateRawEnc    []byte
	CandidateMetaJSON  string
	CandidateArgsJSON  string
	CandidateCheckJSON string
	CandidateCreatedAt string
}

type versionRecord struct {
	ID        string
	SourceID  string
	SHA256    string
	Raw       string
	MetaJSON  string
	ArgsJSON  string
	CheckJSON string
	CreatedAt string
	Encrypted []byte
}

type sourceRow struct {
	ID                  string
	Kind                string
	EncryptedURL        []byte
	Label               string
	ETag                string
	LastModified        string
	AcceptedVersionID   string
	CandidateVersionID  string
	CheckedAt           string
	UpdatedAt           string
	ConsecutiveFailures int
	NextCheckAt         string
	LastError           string
}

const moduleSelectQuery = `
SELECT i.id, i.source_id, i.alias, i.enabled, i.revision, COALESCE(i.archived_at, ''), i.updated_at, i.sensitive_args_json,
       s.kind, COALESCE(s.encrypted_url, x''), s.label, COALESCE(s.accepted_version_id, ''), COALESCE(s.candidate_version_id, ''), COALESCE(s.checked_at, ''), s.updated_at,
       COALESCE(sv.sha256, ''), COALESCE(sv.encrypted_raw, x''), COALESCE(sv.metadata_json, '{}'), COALESCE(sv.arguments_json, '[]'),
       COALESCE(cv.sha256, ''), COALESCE(cv.encrypted_raw, x''), COALESCE(cv.metadata_json, '{}'), COALESCE(cv.arguments_json, '[]'), COALESCE(cv.check_result_json, '{}'), COALESCE(cv.created_at, '')
FROM instances i
JOIN sources s ON s.id = i.source_id
LEFT JOIN source_versions sv ON sv.id = s.accepted_version_id
LEFT JOIN source_versions cv ON cv.id = s.candidate_version_id`

func scanModuleRow(scanner interface{ Scan(dest ...any) error }) (moduleRow, error) {
	var row moduleRow
	var enabled int
	err := scanner.Scan(
		&row.ID, &row.SourceID, &row.Alias, &enabled, &row.Revision, &row.ArchivedAt, &row.UpdatedAt, &row.SensitiveJSON,
		&row.Kind, &row.EncryptedURL, &row.Label, &row.AcceptedVersionID, &row.CandidateVersionID, &row.CheckedAt, &row.SourceUpdatedAt,
		&row.AcceptedSHA, &row.AcceptedRawEnc, &row.AcceptedMetaJSON, &row.AcceptedArgsJSON,
		&row.CandidateSHA, &row.CandidateRawEnc, &row.CandidateMetaJSON, &row.CandidateArgsJSON, &row.CandidateCheckJSON, &row.CandidateCreatedAt,
	)
	if err != nil {
		return moduleRow{}, err
	}
	row.Enabled = enabled == 1
	return row, nil
}

func (s *Service) loadModuleRow(ctx context.Context, id string, requireActive bool) (moduleRow, error) {
	return s.loadModuleRowWith(ctx, s.db, id, requireActive)
}

func (s *Service) loadModuleRowWith(ctx context.Context, q dbQueryer, id string, requireActive bool) (moduleRow, error) {
	row, err := scanModuleRow(q.QueryRowContext(ctx, moduleSelectQuery+` WHERE i.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return moduleRow{}, notFound("MODULE_NOT_FOUND", "未找到模块实例 "+id)
	}
	if err != nil {
		return moduleRow{}, internalError(err)
	}
	if requireActive && row.ArchivedAt != "" {
		return moduleRow{}, notFound("MODULE_NOT_FOUND", "未找到模块实例 "+id)
	}
	return row, nil
}

func parseArgumentDefs(raw string) []ArgumentDef {
	defs := []ArgumentDef{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &defs)
	}
	for i := range defs {
		if defs[i].ReferencedLines == nil {
			defs[i].ReferencedLines = []int{}
		}
	}
	return defs
}

func convertSurgeArgumentDefs(defs []surge.ArgumentDef) []ArgumentDef {
	out := make([]ArgumentDef, 0, len(defs))
	for _, def := range defs {
		refs := def.ReferencedLines
		if refs == nil {
			refs = []int{}
		}
		out = append(out, ArgumentDef{
			Name:               def.Name,
			DefaultValue:       def.DefaultValue,
			HasDefault:         def.HasDefault,
			ReferencedLines:    refs,
			Required:           def.Required,
			SuggestedSensitive: def.SuggestedSensitive,
		})
	}
	return out
}

func argumentDefsFromRaw(raw string, fallbackJSON string) []ArgumentDef {
	if raw != "" {
		return convertSurgeArgumentDefs(surge.Parse(raw).ArgumentDefs)
	}
	return parseArgumentDefs(fallbackJSON)
}

func (s *Service) moduleArgumentDefsFromRow(row moduleRow) ([]ArgumentDef, error) {
	if len(row.AcceptedRawEnc) > 0 {
		raw, err := s.decryptString(row.AcceptedRawEnc)
		if err != nil {
			return nil, internalError(err)
		}
		return argumentDefsFromRaw(raw, row.AcceptedArgsJSON), nil
	}
	return parseArgumentDefs(row.AcceptedArgsJSON), nil
}

func parseMetadata(raw string) moduleMetadata {
	var meta moduleMetadata
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &meta)
	}
	if strings.TrimSpace(meta.Name) == "" {
		meta.Name = "未命名模块"
	}
	return meta
}

func (s *Service) loadCustomValues(ctx context.Context, instanceID string) (map[string]string, error) {
	return s.loadCustomValuesWith(ctx, s.db, instanceID)
}

func (s *Service) loadCustomValuesWith(ctx context.Context, q dbQueryer, instanceID string) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, encrypted_value FROM argument_values WHERE instance_id = ? ORDER BY name ASC`, instanceID)
	if err != nil {
		return nil, internalError(err)
	}
	type encryptedValue struct {
		name string
		blob []byte
	}
	values := make([]encryptedValue, 0)
	for rows.Next() {
		var item encryptedValue
		if err := rows.Scan(&item.name, &item.blob); err != nil {
			_ = rows.Close()
			return nil, internalError(err)
		}
		values = append(values, item)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, internalError(err)
	}
	out := make(map[string]string, len(values))
	for _, item := range values {
		plain, err := s.decryptString(item.blob)
		if err != nil {
			return nil, internalError(err)
		}
		out[item.name] = plain
	}
	return out, nil
}

func (s *Service) hydrateModule(ctx context.Context, row moduleRow) (ModuleInstance, error) {
	return s.hydrateModuleWith(ctx, s.db, row)
}

func (s *Service) hydrateModuleWith(ctx context.Context, q dbQueryer, row moduleRow) (ModuleInstance, error) {
	acceptedRaw, err := s.decryptString(row.AcceptedRawEnc)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	customValues, err := s.loadCustomValuesWith(ctx, q, row.ID)
	if err != nil {
		return ModuleInstance{}, err
	}
	sensitive := []string{}
	_ = json.Unmarshal([]byte(row.SensitiveJSON), &sensitive)
	if sensitive == nil {
		sensitive = []string{}
	}
	meta := parseMetadata(row.AcceptedMetaJSON)
	inst := ModuleInstance{
		ID:            row.ID,
		SourceID:      row.SourceID,
		Kind:          row.Kind,
		SourceLabel:   row.Label,
		UpstreamName:  meta.Name,
		UpstreamDesc:  meta.Desc,
		ArgumentsDesc: meta.ArgumentsDesc,
		System:        meta.System,
		Requirement:   meta.Requirement,
		Alias:         row.Alias,
		Enabled:       row.Enabled,
		Revision:      row.Revision,
		SHA256:        row.AcceptedSHA,
		RawContent:    acceptedRaw,
		ArgumentDefs:  argumentDefsFromRaw(acceptedRaw, row.AcceptedArgsJSON),
		CustomValues:  customValues,
		SensitiveArgs: sensitive,
		CheckedAt:     normalizeTime(row.CheckedAt),
		UpdatedAt:     normalizeTime(row.UpdatedAt),
		ArchivedAt:    normalizeTime(row.ArchivedAt),
	}
	if row.Kind == "url" {
		inst.MaskedURL = row.Label
		if inst.SourceLabel == "" {
			inst.SourceLabel = row.Label
		}
	} else if inst.SourceLabel == "" {
		if row.Kind == "file" {
			inst.SourceLabel = "本地上传文件"
		} else {
			inst.SourceLabel = "手工粘贴文本"
		}
	}
	if row.CandidateVersionID != "" {
		candRaw, err := s.decryptString(row.CandidateRawEnc)
		if err != nil {
			return ModuleInstance{}, internalError(err)
		}
		var check checkResultJSON
		_ = json.Unmarshal([]byte(row.CandidateCheckJSON), &check)
		if check.RiskFlags == nil {
			check.RiskFlags = []string{}
		}
		if strings.TrimSpace(check.Summary) == "" {
			check.Summary = "检测到上游内容更新"
		}
		detectedAt := row.CandidateCreatedAt
		if detectedAt == "" {
			detectedAt = row.CheckedAt
		}
		inst.CandidateUpdate = &CandidateUpdate{
			VersionID:  row.CandidateVersionID,
			SHA256:     row.CandidateSHA,
			RawContent: candRaw,
			DetectedAt: normalizeTime(detectedAt),
			RiskFlags:  check.RiskFlags,
			Summary:    check.Summary,
		}
	}
	return inst, nil
}

// GetModule returns an active module instance with sensitive values masked.
func (s *Service) GetModule(ctx context.Context, id string) (ModuleInstance, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	mod, err := s.hydrateModule(ctx, row)
	if err != nil {
		return ModuleInstance{}, err
	}
	return maskSensitiveModule(mod), nil
}

// ModuleFilter constrains module instance listing and pagination.
type ModuleFilter struct {
	Query     string
	Kind      string
	Enabled   *bool
	HasUpdate *bool
	Limit     int
	Offset    int
}

// ListModules returns all active module instances newest first.
func (s *Service) ListModules(ctx context.Context) ([]ModuleInstance, error) {
	items, _, err := s.ListModulesFiltered(ctx, ModuleFilter{})
	return items, err
}

// ListModulesFiltered returns matching active module instances newest first and the total count before pagination.
func (s *Service) ListModulesFiltered(ctx context.Context, f ModuleFilter) ([]ModuleInstance, int, error) {
	var conds = []string{"i.archived_at IS NULL"}
	var args []any
	if kind := strings.ToLower(strings.TrimSpace(f.Kind)); kind != "" {
		conds = append(conds, "s.kind = ?")
		args = append(args, kind)
	}
	if f.Enabled != nil {
		conds = append(conds, "i.enabled = ?")
		args = append(args, boolToInt(*f.Enabled))
	}
	if f.HasUpdate != nil {
		if *f.HasUpdate {
			conds = append(conds, "s.candidate_version_id IS NOT NULL AND s.candidate_version_id <> ''")
		} else {
			conds = append(conds, "(s.candidate_version_id IS NULL OR s.candidate_version_id = '')")
		}
	}
	query := `SELECT i.id FROM instances i JOIN sources s ON s.id = i.source_id WHERE ` +
		strings.Join(conds, " AND ") + ` ORDER BY i.created_at DESC, i.rowid DESC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, internalError(err)
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, 0, internalError(err)
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, 0, internalError(err)
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	matched := make([]ModuleInstance, 0, len(ids))
	for _, id := range ids {
		mod, err := s.GetModule(ctx, id)
		if err != nil {
			return nil, 0, err
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(mod.Alias), q) &&
				!strings.Contains(strings.ToLower(mod.UpstreamName), q) &&
				!strings.Contains(strings.ToLower(mod.SourceLabel), q) {
				continue
			}
		}
		matched = append(matched, mod)
	}
	total := len(matched)
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []ModuleInstance{}, total, nil
	}
	end := total
	if f.Limit > 0 && offset+f.Limit < end {
		end = offset + f.Limit
	}
	return matched[offset:end], total, nil
}

func encodeModuleMetadata(parsed surge.ParsedModule) string {
	raw, _ := json.Marshal(moduleMetadata{
		Name:          parsed.UpstreamName,
		Desc:          parsed.UpstreamDesc,
		ArgumentsDesc: parsed.ArgumentsDesc,
		System:        parsed.System,
		Requirement:   parsed.Requirement,
	})
	return string(raw)
}

func encodeArgumentDefs(parsed surge.ParsedModule) string {
	raw, _ := json.Marshal(parsed.ArgumentDefs)
	return string(raw)
}

func suggestedSensitiveArgs(parsed surge.ParsedModule) []string {
	names := make([]string, 0)
	for _, def := range parsed.ArgumentDefs {
		if def.SuggestedSensitive {
			names = append(names, def.Name)
		}
	}
	return names
}

func parseModuleContent(raw string) (string, surge.ParsedModule, error) {
	if !utf8.ValidString(raw) {
		return "", surge.ParsedModule{}, badRequest("INVALID_ENCODING", "模块内容不是有效的 UTF-8 文本")
	}
	if len(raw) > maxLocalModuleBytes {
		return "", surge.ParsedModule{}, unprocessable("RESPONSE_TOO_LARGE", "模块内容超过 2 MiB 上限")
	}
	normalized := surge.Normalize(raw)
	if strings.TrimSpace(normalized) == "" {
		return "", surge.ParsedModule{}, badRequest("EMPTY_MODULE_CONTENT", "模块内容不能为空")
	}
	return normalized, surge.Parse(normalized), nil
}

func (s *Service) insertModule(ctx context.Context, actor, kind, sourceLabel, maskedURL, rawURL, rawContent, alias, etag, lastModified, action, detail string) (ModuleInstance, error) {
	normalized, parsed, err := parseModuleContent(rawContent)
	if err != nil {
		return ModuleInstance{}, err
	}
	now := formatTime(s.now())
	sourceID := newID("src_", 8)
	versionID := newID("ver_", 8)
	instanceID := newID("m_", 8)
	if strings.TrimSpace(alias) == "" {
		alias = parsed.UpstreamName
	}
	if strings.TrimSpace(alias) == "" {
		alias = "未命名模块实例"
	}
	if kind == "file" && strings.TrimSpace(sourceLabel) == "" {
		sourceLabel = "本地上传文件"
	}
	if kind == "text" && strings.TrimSpace(sourceLabel) == "" {
		sourceLabel = "手工粘贴文本"
	}
	if kind == "url" && strings.TrimSpace(sourceLabel) == "" {
		sourceLabel = maskedURL
	}

	encryptedRaw, err := s.encryptString(normalized)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	var encryptedURL []byte
	if kind == "url" && rawURL != "" {
		encryptedURL, err = s.encryptString(rawURL)
		if err != nil {
			return ModuleInstance{}, internalError(err)
		}
	}
	metaJSON := encodeModuleMetadata(parsed)
	argsJSON := encodeArgumentDefs(parsed)
	sensitiveJSON, _ := json.Marshal(suggestedSensitiveArgs(parsed))
	sha := sha256Hex([]byte(normalized))

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO sources (id, kind, encrypted_url, key_version, etag, last_modified, checked_at, accepted_version_id, created_at, updated_at, label)
VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
		sourceID, kind, encryptedURL, s.box.KeyVersion(), etag, lastModified, now, now, now, sourceLabel); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO source_versions (id, source_id, sha256, encrypted_raw, key_version, metadata_json, arguments_json, check_result_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, '{}', ?)`,
		versionID, sourceID, sha, encryptedRaw, s.box.KeyVersion(), metaJSON, argsJSON, now); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sources SET accepted_version_id = ? WHERE id = ?`, versionID, sourceID); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO instances (id, source_id, alias, enabled, revision, created_at, updated_at, sensitive_args_json)
VALUES (?, ?, ?, 1, 1, ?, ?, ?)`,
		instanceID, sourceID, alias, now, now, string(sensitiveJSON)); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	auditDetail := detail
	if action == "module.import_text" || action == "module.import_file" {
		auditDetail = "导入本地模块「" + alias + "」"
	}
	if err := s.recordAuditWith(ctx, tx, actor, action, "module", instanceID, alias, "success", auditDetail); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	return s.GetModule(ctx, instanceID)
}

// ImportText imports a module instance from pasted text or an uploaded file.
func (s *Service) ImportText(ctx context.Context, actor string, req ImportTextRequest) (ModuleInstance, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "text" && kind != "file" {
		return ModuleInstance{}, badRequest("INVALID_SOURCE_KIND", "kind must be text or file")
	}
	action := "module.import_text"
	if kind == "file" {
		action = "module.import_file"
	}
	return s.insertModule(ctx, actor, kind, strings.TrimSpace(req.SourceLabel), "", "", req.RawContent, strings.TrimSpace(req.Alias), "", "", action, "")
}

func mapFetchError(err error) *Error {
	var fe *fetch.Error
	if errors.As(err, &fe) {
		status := http.StatusBadGateway
		switch fe.Code {
		case "INVALID_URL", "HTTPS_REQUIRED":
			status = http.StatusBadRequest
		case "SSRF_BLOCKED":
			status = http.StatusBadRequest
		case "INVALID_CONTENT_TYPE", "RESPONSE_TOO_LARGE", "INVALID_ENCODING", "EMPTY_RESPONSE", "INVALID_MODULE_CONTENT":
			status = http.StatusUnprocessableEntity
		case "UPSTREAM_TIMEOUT", "UPSTREAM_HTTP_ERROR", "UPSTREAM_UNAVAILABLE", "TOO_MANY_REDIRECTS":
			status = http.StatusBadGateway
		}
		return &Error{Status: status, Code: fe.Code, Message: fe.Message}
	}
	return &Error{Status: http.StatusBadGateway, Code: "UPSTREAM_UNAVAILABLE", Message: err.Error()}
}

func maskSourceURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Scheme + "://" + u.Host + u.Path
}

// ImportURL fetches a remote module URL and creates a source/version/instance.
func (s *Service) ImportURL(ctx context.Context, actor, rawURL, alias string) (ModuleInstance, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := fetch.ValidateURL(rawURL); err != nil {
		return ModuleInstance{}, mapFetchError(err)
	}
	u, _ := url.Parse(rawURL)
	masked := maskSourceURL(rawURL)
	resp, err := s.fetcher.Fetch(ctx, fetch.Request{URL: rawURL})
	if err != nil {
		return ModuleInstance{}, mapFetchError(err)
	}
	if resp.NotModified || len(resp.Body) == 0 {
		return ModuleInstance{}, &Error{Status: http.StatusUnprocessableEntity, Code: "EMPTY_RESPONSE", Message: "upstream returned no module content"}
	}
	detail := fmt.Sprintf("从 %s 导入远程模块", u.Hostname())
	return s.insertModule(ctx, actor, "url", masked, masked, rawURL, string(resp.Body), alias, resp.ETag, resp.LastModified, "module.import_url", detail)
}

// BatchImportURLs imports each URL independently with bounded concurrency and returns per-line results in input order.
func (s *Service) BatchImportURLs(ctx context.Context, actor string, urls []string) []BatchImportLineResult {
	type item struct {
		idx   int
		input string
	}
	items := make([]item, 0, len(urls))
	for idx, raw := range urls {
		input := strings.TrimSpace(raw)
		if input == "" {
			continue
		}
		items = append(items, item{idx: idx, input: input})
	}
	results := make([]BatchImportLineResult, len(items))
	tasks := make([]func(context.Context) error, len(items))
	for i, it := range items {
		i, it := i, it
		tasks[i] = func(taskCtx context.Context) error {
			result := BatchImportLineResult{
				ID:    fmt.Sprintf("imp_%d_%s", it.idx, randomHex(3)),
				Input: it.input,
			}
			inst, err := s.ImportURL(taskCtx, actor, it.input, "")
			if err != nil {
				result.Status = "error"
				if relErr, ok := err.(*Error); ok {
					result.ErrorCode = relErr.Code
					result.ErrorMessage = relErr.Message
				} else {
					result.ErrorCode = "INTERNAL_ERROR"
					result.ErrorMessage = err.Error()
				}
				results[i] = result
				return nil
			}
			result.Status = "success"
			result.InstanceID = inst.ID
			result.Alias = inst.Alias
			results[i] = result
			return nil
		}
	}
	jobs.NewScheduler(s.checkInterval, fetch.DefaultConcurrency).RunConcurrent(ctx, tasks)
	return results
}

// DuplicateModule creates a new instance sharing the origin source.
func (s *Service) DuplicateModule(ctx context.Context, actor, sourceModuleID, alias string) (ModuleInstance, error) {
	origin, err := s.loadModuleRow(ctx, sourceModuleID, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		alias = origin.Alias + " · 副本"
	}
	newInstanceID := newID("m_", 8)
	now := formatTime(s.now())

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO instances (id, source_id, alias, enabled, revision, created_at, updated_at, sensitive_args_json)
VALUES (?, ?, ?, 1, 1, ?, ?, ?)`,
		newInstanceID, origin.SourceID, alias, now, now, origin.SensitiveJSON); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := copyArgumentValues(ctx, tx, sourceModuleID, newInstanceID, now); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "module.clone_instance", "module", newInstanceID, alias, "success", "基于同源 "+origin.SourceID+" 创建独立实例（共享上游，参数与启停互不干扰）"); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	return s.GetModule(ctx, newInstanceID)
}

func copyArgumentValues(ctx context.Context, tx *sql.Tx, fromID, toID, now string) error {
	rows, err := tx.QueryContext(ctx, `SELECT name, encrypted_value, key_version, is_sensitive FROM argument_values WHERE instance_id = ?`, fromID)
	if err != nil {
		return err
	}
	type row struct {
		name       string
		value      []byte
		keyVersion int
		sensitive  int
	}
	items := make([]row, 0)
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.name, &r.value, &r.keyVersion, &r.sensitive); err != nil {
			_ = rows.Close()
			return err
		}
		items = append(items, r)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, item := range items {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO argument_values (instance_id, name, encrypted_value, key_version, is_sensitive, updated_at)
VALUES (?, ?, ?, ?, ?, ?)`, toID, item.name, item.value, item.keyVersion, item.sensitive, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) impactedSubscriptionsForInstance(ctx context.Context, execer auditExecutor, instanceID, now string, bumpDraft bool) ([]ImpactedSubscription, error) {
	rows, err := execer.QueryContext(ctx, `
SELECT DISTINCT s.id, s.name, s.slug
FROM subscriptions s JOIN members m ON m.subscription_id = s.id
WHERE m.instance_id = ?
ORDER BY s.created_at ASC, s.rowid ASC`, instanceID)
	if err != nil {
		return nil, err
	}
	impacted := make([]ImpactedSubscription, 0)
	for rows.Next() {
		var sub ImpactedSubscription
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Slug); err != nil {
			_ = rows.Close()
			return nil, err
		}
		impacted = append(impacted, sub)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	for _, sub := range impacted {
		if bumpDraft {
			if _, err := execer.ExecContext(ctx, `UPDATE subscriptions SET draft_revision = draft_revision + 1, manual_draft = 1, updated_at = ? WHERE id = ?`, now, sub.ID); err != nil {
				return nil, err
			}
		}
	}
	return impacted, nil
}

// UpdateModule updates alias and/or enabled state.
func (s *Service) UpdateModule(ctx context.Context, actor, id string, alias *string, enabled *bool) (ModuleInstance, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	newAlias := row.Alias
	newEnabled := row.Enabled
	if alias != nil {
		trimmed := strings.TrimSpace(*alias)
		if trimmed == "" {
			return ModuleInstance{}, badRequest("INVALID_ALIAS", "模块实例别名不能为空")
		}
		newAlias = trimmed
	}
	if enabled != nil {
		newEnabled = *enabled
	}
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE instances SET alias = ?, enabled = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
		newAlias, boolToInt(newEnabled), now, id); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if _, err := s.impactedSubscriptionsForInstance(ctx, tx, id, now, true); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "module.update", "module", id, newAlias, "success", fmt.Sprintf("更新模块配置（启用=%v）", newEnabled)); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	return s.GetModule(ctx, id)
}

// ArchiveModule archives a module that is not referenced by any subscription.
func (s *Service) ArchiveModule(ctx context.Context, actor, id string) error {
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return internalError(err)
	}
	defer func() { _ = tx.Rollback() }()

	row, err := s.loadModuleRowWith(ctx, tx, id, true)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
SELECT DISTINCT s.id, s.name, s.slug
FROM subscriptions s JOIN members m ON m.subscription_id = s.id
WHERE m.instance_id = ?
ORDER BY s.created_at ASC, s.rowid ASC`, id)
	if err != nil {
		return internalError(err)
	}
	subs := make([]ImpactedSubscription, 0)
	for rows.Next() {
		var sub ImpactedSubscription
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Slug); err != nil {
			_ = rows.Close()
			return internalError(err)
		}
		subs = append(subs, sub)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return internalError(err)
	}
	if len(subs) > 0 {
		return apiErrorDetail(http.StatusConflict, "MODULE_IN_USE",
			fmt.Sprintf("模块「%s」仍被 %d 个订阅引用，请先从对应订阅解除关联后再归档删除。", row.Alias, len(subs)),
			map[string]any{"subscriptions": subs})
	}
	if _, err := tx.ExecContext(ctx, `UPDATE instances SET archived_at = ?, revision = revision + 1, updated_at = ? WHERE id = ? AND archived_at IS NULL`, now, now, id); err != nil {
		return internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "module.archive", "module", id, row.Alias, "success", "归档模块实例「"+row.Alias+"」"); err != nil {
		return internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return internalError(err)
	}
	return nil
}

// GetModuleArguments returns argument definitions and effective values.
func (s *Service) GetModuleArguments(ctx context.Context, id string) ([]ArgumentView, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return nil, err
	}
	defs, err := s.moduleArgumentDefsFromRow(row)
	if err != nil {
		return nil, err
	}
	custom, err := s.loadCustomValues(ctx, id)
	if err != nil {
		return nil, err
	}
	sensitive := map[string]bool{}
	var sensitiveList []string
	_ = json.Unmarshal([]byte(row.SensitiveJSON), &sensitiveList)
	for _, name := range sensitiveList {
		sensitive[name] = true
	}
	views := make([]ArgumentView, 0, len(defs))
	for _, def := range defs {
		isSens := sensitive[def.Name]
		defVal := def.DefaultValue
		if isSens && defVal != nil && *defVal != "" {
			masked := sensitiveMask
			defVal = &masked
		}
		view := ArgumentView{
			Name:            def.Name,
			DefaultValue:    defVal,
			HasDefault:      def.HasDefault,
			IsSensitive:     isSens,
			ReferencedLines: def.ReferencedLines,
			Required:        def.Required,
		}
		if view.ReferencedLines == nil {
			view.ReferencedLines = []int{}
		}
		if customVal, ok := custom[def.Name]; ok {
			val := customVal
			if view.IsSensitive && val != "" {
				val = sensitiveMask
			}
			view.CustomValue = &val
			view.HasCustomValue = true
			effective := val
			view.EffectiveValue = &effective
			view.Source = "instance"
		} else if def.HasDefault && def.DefaultValue != nil {
			effective := *def.DefaultValue
			if view.IsSensitive && effective != "" {
				effective = sensitiveMask
			}
			view.EffectiveValue = &effective
			view.Source = "default"
		} else {
			view.Source = "missing"
		}
		views = append(views, view)
	}
	return views, nil
}

// PatchModuleArguments validates and persists instance argument overrides.
func (s *Service) PatchModuleArguments(ctx context.Context, actor, id string, req PatchArgumentsRequest) (PatchArgumentsResponse, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return PatchArgumentsResponse{}, err
	}
	defs, err := s.moduleArgumentDefsFromRow(row)
	if err != nil {
		return PatchArgumentsResponse{}, err
	}
	declared := make(map[string]bool, len(defs))
	for _, def := range defs {
		declared[def.Name] = true
	}
	unsetSet := make(map[string]bool, len(req.Unset))
	for _, name := range req.Unset {
		if !declared[name] {
			return PatchArgumentsResponse{}, badRequest("UNKNOWN_ARGUMENT", "未知参数「"+name+"」")
		}
		unsetSet[name] = true
	}
	for name, value := range req.Set {
		if !declared[name] {
			return PatchArgumentsResponse{}, badRequest("UNKNOWN_ARGUMENT", "未知参数「"+name+"」")
		}
		if unsetSet[name] {
			return PatchArgumentsResponse{}, badRequest("ARGUMENT_SET_UNSET_CONFLICT", "参数「"+name+"」不能同时出现在 set 与 unset 中")
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return PatchArgumentsResponse{}, unprocessable("INVALID_ARG_VALUE", "参数「"+name+"」包含非法换行符或 NUL 字符")
		}
	}
	var prevSensitiveList []string
	_ = json.Unmarshal([]byte(row.SensitiveJSON), &prevSensitiveList)
	var sensitiveList []string
	if req.SensitiveArgs != nil {
		seen := map[string]bool{}
		for _, name := range *req.SensitiveArgs {
			if declared[name] && !seen[name] {
				seen[name] = true
				sensitiveList = append(sensitiveList, name)
			}
		}
	} else {
		sensitiveList = prevSensitiveList
		if sensitiveList == nil {
			sensitiveList = []string{}
		}
	}
	sensitiveJSON, _ := json.Marshal(sensitiveList)
	existingValues, err := s.loadCustomValues(ctx, id)
	if err != nil {
		return PatchArgumentsResponse{}, err
	}
	sensitiveSet := make(map[string]bool, len(sensitiveList))
	wasSensitive := make(map[string]bool, len(sensitiveList)+len(prevSensitiveList))
	for _, sens := range sensitiveList {
		sensitiveSet[sens] = true
		wasSensitive[sens] = true
	}
	for _, sens := range prevSensitiveList {
		wasSensitive[sens] = true
	}
	now := formatTime(s.now())

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PatchArgumentsResponse{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	for name, value := range req.Set {
		if value == sensitiveMask && wasSensitive[name] {
			if existingVal, ok := existingValues[name]; ok {
				value = existingVal
			} else {
				return PatchArgumentsResponse{}, unprocessable("INVALID_ARG_VALUE", "敏感参数「"+name+"」不能保存占位掩码，请输入真实值")
			}
		}
		encrypted, err := s.encryptString(value)
		if err != nil {
			return PatchArgumentsResponse{}, internalError(err)
		}
		sensitiveFlag := 0
		if sensitiveSet[name] {
			sensitiveFlag = 1
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO argument_values (instance_id, name, encrypted_value, key_version, is_sensitive, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(instance_id, name) DO UPDATE SET
  encrypted_value = excluded.encrypted_value,
  is_sensitive = excluded.is_sensitive,
  key_version = excluded.key_version,
  updated_at = excluded.updated_at`,
			id, name, encrypted, s.box.KeyVersion(), sensitiveFlag, now); err != nil {
			return PatchArgumentsResponse{}, internalError(err)
		}
	}
	for _, name := range req.Unset {
		if _, err := tx.ExecContext(ctx, `DELETE FROM argument_values WHERE instance_id = ? AND name = ?`, id, name); err != nil {
			return PatchArgumentsResponse{}, internalError(err)
		}
	}
	if req.SensitiveArgs != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE argument_values SET is_sensitive = 0 WHERE instance_id = ?`, id); err != nil {
			return PatchArgumentsResponse{}, internalError(err)
		}
		for _, sens := range sensitiveList {
			if _, err := tx.ExecContext(ctx, `UPDATE argument_values SET is_sensitive = 1 WHERE instance_id = ? AND name = ?`, id, sens); err != nil {
				return PatchArgumentsResponse{}, internalError(err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE instances SET sensitive_args_json = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
		string(sensitiveJSON), now, id); err != nil {
		return PatchArgumentsResponse{}, internalError(err)
	}
	impacted, err := s.impactedSubscriptionsForInstance(ctx, tx, id, now, true)
	if err != nil {
		return PatchArgumentsResponse{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "module.arguments_patch", "module", id, row.Alias, "success",
		fmt.Sprintf("保存参数修改（set %d 项，unset %d 项）", len(req.Set), len(req.Unset))); err != nil {
		return PatchArgumentsResponse{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return PatchArgumentsResponse{}, internalError(err)
	}
	mod, err := s.GetModule(ctx, id)
	if err != nil {
		return PatchArgumentsResponse{}, err
	}
	return PatchArgumentsResponse{Module: mod, ImpactedSubscriptions: impacted}, nil
}

func (s *Service) loadSourceRow(ctx context.Context, sourceID string) (sourceRow, error) {
	var src sourceRow
	err := s.db.QueryRowContext(ctx, `
SELECT id, kind, COALESCE(encrypted_url, x''), label, etag, last_modified,
       COALESCE(accepted_version_id, ''), COALESCE(candidate_version_id, ''), COALESCE(checked_at, ''), updated_at,
       COALESCE(consecutive_failures, 0), COALESCE(next_check_at, ''), COALESCE(last_error, '')
FROM sources WHERE id = ?`, sourceID).Scan(
		&src.ID, &src.Kind, &src.EncryptedURL, &src.Label, &src.ETag, &src.LastModified,
		&src.AcceptedVersionID, &src.CandidateVersionID, &src.CheckedAt, &src.UpdatedAt,
		&src.ConsecutiveFailures, &src.NextCheckAt, &src.LastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return sourceRow{}, notFound("SOURCE_NOT_FOUND", "未找到上游来源")
	}
	if err != nil {
		return sourceRow{}, internalError(err)
	}
	return src, nil
}

func (s *Service) loadVersion(ctx context.Context, versionID string) (versionRecord, error) {
	var v versionRecord
	err := s.db.QueryRowContext(ctx, `
SELECT id, source_id, sha256, encrypted_raw, metadata_json, arguments_json, check_result_json, created_at
FROM source_versions WHERE id = ?`, versionID).Scan(
		&v.ID, &v.SourceID, &v.SHA256, &v.Encrypted, &v.MetaJSON, &v.ArgsJSON, &v.CheckJSON, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return versionRecord{}, nil
	}
	if err != nil {
		return versionRecord{}, internalError(err)
	}
	raw, err := s.decryptString(v.Encrypted)
	if err != nil {
		return versionRecord{}, internalError(err)
	}
	v.Raw = raw
	return v, nil
}

type sourceCheckOutcome struct {
	NotModified bool
	Unchanged   bool
	Candidate   *CandidateUpdate
}

func (s *Service) recordSourceFailure(ctx context.Context, sourceID string, cause error) {
	now := s.now()
	nowStr := formatTime(now)
	var failures int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(consecutive_failures, 0) FROM sources WHERE id = ?`, sourceID).Scan(&failures)
	failures++
	nextCheck := now.Add(sourceRetryDelay(failures, s.checkInterval))
	errMsg := mapFetchError(cause).Message
	if relErr, ok := cause.(*Error); ok {
		errMsg = relErr.Message
	}
	_, _ = s.db.ExecContext(ctx, `
UPDATE sources SET consecutive_failures = ?, next_check_at = ?, last_error = ?, checked_at = ?, updated_at = ? WHERE id = ?`,
		failures, formatTime(nextCheck), errMsg, nowStr, nowStr, sourceID)
}

func (s *Service) checkSource(ctx context.Context, actor, sourceID string) (sourceCheckOutcome, error) {
	src, err := s.loadSourceRow(ctx, sourceID)
	if err != nil {
		return sourceCheckOutcome{}, err
	}
	now := formatTime(s.now())
	if src.Kind != "url" {
		if _, err := s.db.ExecContext(ctx, `UPDATE sources SET checked_at = ?, updated_at = ?, consecutive_failures = 0, next_check_at = NULL, last_error = '' WHERE id = ?`, now, now, sourceID); err != nil {
			return sourceCheckOutcome{}, internalError(err)
		}
		_, _ = s.touchSubscriptionsForSource(ctx, s.db, sourceID, now, false, false)
		return sourceCheckOutcome{Unchanged: true}, nil
	}
	rawURL, err := s.decryptString(src.EncryptedURL)
	if err != nil {
		return sourceCheckOutcome{}, internalError(err)
	}
	// Revalidate pending candidates after a switch to direct updates. A 304
	// would otherwise leave the candidate waiting indefinitely.
	if unattended.DirectUpdate(ctx) && src.CandidateVersionID != "" {
		src.ETag, src.LastModified = "", ""
	}
	resp, err := s.fetcher.Fetch(ctx, fetch.Request{URL: rawURL, ETag: src.ETag, LastModified: src.LastModified})
	if err != nil {
		s.recordSourceFailure(ctx, sourceID, err)
		return sourceCheckOutcome{}, mapFetchError(err)
	}
	if resp.NotModified {
		if _, err := s.db.ExecContext(ctx, `
UPDATE sources SET checked_at = ?,
  etag = CASE WHEN ? <> '' THEN ? ELSE etag END,
  last_modified = CASE WHEN ? <> '' THEN ? ELSE last_modified END,
  consecutive_failures = 0, next_check_at = NULL, last_error = ''
WHERE id = ?`, now, resp.ETag, resp.ETag, resp.LastModified, resp.LastModified, sourceID); err != nil {
			return sourceCheckOutcome{}, internalError(err)
		}
		_, _ = s.touchSubscriptionsForSource(ctx, s.db, sourceID, now, false, false)
		return sourceCheckOutcome{NotModified: true}, nil
	}
	normalized, parsed, err := parseModuleContent(string(resp.Body))
	if err != nil {
		s.recordSourceFailure(ctx, sourceID, err)
		return sourceCheckOutcome{}, &Error{Status: http.StatusUnprocessableEntity, Code: "INVALID_MODULE_CONTENT", Message: "upstream content is not a valid module"}
	}
	sha := sha256Hex([]byte(normalized))

	acceptedRaw := ""
	if src.AcceptedVersionID != "" {
		accepted, err := s.loadVersion(ctx, src.AcceptedVersionID)
		if err != nil {
			return sourceCheckOutcome{}, err
		}
		acceptedRaw = accepted.Raw
		if accepted.SHA256 == sha {
			if _, err := s.db.ExecContext(ctx, `
UPDATE sources SET candidate_version_id = NULL, etag = ?, last_modified = ?, checked_at = ?,
  consecutive_failures = 0, next_check_at = NULL, last_error = '' WHERE id = ?`,
				resp.ETag, resp.LastModified, now, sourceID); err != nil {
				return sourceCheckOutcome{}, internalError(err)
			}
			_, _ = s.touchSubscriptionsForSource(ctx, s.db, sourceID, now, false, false)
			return sourceCheckOutcome{Unchanged: true}, nil
		}
	}

	assessment := unattended.AssessChange(acceptedRaw, normalized)
	riskFlags := make([]string, 0, len(assessment.Risks))
	for _, risk := range assessment.Risks {
		riskFlags = append(riskFlags, string(risk.Code))
	}
	summary := "检测到上游内容更新"
	if len(riskFlags) > 0 {
		summary = "检测到上游变更：" + strings.Join(riskFlags, ", ")
	}
	checkJSON, _ := json.Marshal(checkResultJSON{RiskFlags: riskFlags, Summary: summary})
	metaJSON := encodeModuleMetadata(parsed)
	argsJSON := encodeArgumentDefs(parsed)

	var existingID string
	err = s.db.QueryRowContext(ctx, `SELECT id FROM source_versions WHERE source_id = ? AND sha256 = ?`, sourceID, sha).Scan(&existingID)
	var versionID string
	if errors.Is(err, sql.ErrNoRows) {
		versionID = newID("ver_", 8)
		encrypted, err := s.encryptString(normalized)
		if err != nil {
			return sourceCheckOutcome{}, internalError(err)
		}
		if _, err := s.db.ExecContext(ctx, `
INSERT INTO source_versions (id, source_id, sha256, encrypted_raw, key_version, metadata_json, arguments_json, check_result_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			versionID, sourceID, sha, encrypted, s.box.KeyVersion(), metaJSON, argsJSON, string(checkJSON), now); err != nil {
			return sourceCheckOutcome{}, internalError(err)
		}
	} else if err != nil {
		return sourceCheckOutcome{}, internalError(err)
	} else {
		versionID = existingID
		if _, err := s.db.ExecContext(ctx, `UPDATE source_versions SET check_result_json = ? WHERE id = ?`, string(checkJSON), versionID); err != nil {
			return sourceCheckOutcome{}, internalError(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `
UPDATE sources SET candidate_version_id = ?, etag = ?, last_modified = ?, checked_at = ?, updated_at = ?,
  consecutive_failures = 0, next_check_at = NULL, last_error = '' WHERE id = ?`,
		versionID, resp.ETag, resp.LastModified, now, now, sourceID); err != nil {
		return sourceCheckOutcome{}, internalError(err)
	}
	_, _ = s.touchSubscriptionsForSource(ctx, s.db, sourceID, now, false, false)
	_ = s.recordAudit(ctx, actor, "source.candidate_detected", "source", sourceID, maskSourceURL(rawURL), "success", summary)
	s.dispatchNotification(notify.EventCandidateDetected, "检测到模块新版本", maskSourceURL(rawURL)+"："+summary)
	return sourceCheckOutcome{
		Candidate: &CandidateUpdate{
			VersionID:  versionID,
			SHA256:     sha,
			RawContent: normalized,
			DetectedAt: now,
			RiskFlags:  riskFlags,
			Summary:    summary,
		},
	}, nil
}

// CheckModuleUpdate checks the module's upstream source for a candidate update.
func (s *Service) CheckModuleUpdate(ctx context.Context, actor, id string) (ModuleInstance, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	outcome, err := s.checkSource(ctx, actor, row.SourceID)
	if err != nil {
		return ModuleInstance{}, err
	}
	detail := "已是最新版本"
	if outcome.NotModified {
		detail = "上游未变化（304）"
	} else if outcome.Candidate != nil {
		detail = "发现新版本可更新"
	}
	_ = s.recordAudit(ctx, actor, "module.check_update", "module", id, row.Alias, "success", detail)
	return s.GetModule(ctx, id)
}

// CheckAllResult summarizes a check-all operation.
type CheckAllResult struct {
	Checked     int `json:"checked"`
	WithUpdates int `json:"withUpdates"`
	Failed      int `json:"failed"`
}

// CheckAllUpdates checks every source used by active modules, deduplicated by source, with bounded concurrency.
func (s *Service) CheckAllUpdates(ctx context.Context, actor string) (CheckAllResult, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT i.id, i.source_id, COALESCE(s.candidate_version_id, '')
FROM instances i JOIN sources s ON s.id = i.source_id
WHERE i.archived_at IS NULL
ORDER BY i.created_at ASC, i.rowid ASC`)
	if err != nil {
		return CheckAllResult{}, internalError(err)
	}
	type item struct {
		id, sourceID, candidateID string
	}
	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.sourceID, &it.candidateID); err != nil {
			_ = rows.Close()
			return CheckAllResult{}, internalError(err)
		}
		items = append(items, it)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return CheckAllResult{}, internalError(err)
	}
	checkedSources := map[string]bool{}
	sourceIDs := make([]string, 0, len(items))
	for _, it := range items {
		if checkedSources[it.sourceID] {
			continue
		}
		checkedSources[it.sourceID] = true
		sourceIDs = append(sourceIDs, it.sourceID)
	}
	tasks := make([]func(context.Context) error, len(sourceIDs))
	for i, srcID := range sourceIDs {
		srcID := srcID
		tasks[i] = func(taskCtx context.Context) error {
			_, checkErr := s.checkSource(taskCtx, actor, srcID)
			return checkErr
		}
	}
	taskErrs := jobs.NewScheduler(s.checkInterval, fetch.DefaultConcurrency).RunConcurrent(ctx, tasks)
	failed := 0
	for _, taskErr := range taskErrs {
		if taskErr != nil {
			failed++
		}
	}
	withUpdates := 0
	rows2, err := s.db.QueryContext(ctx, `
SELECT COUNT(1) FROM instances i JOIN sources s ON s.id = i.source_id
WHERE i.archived_at IS NULL AND s.candidate_version_id IS NOT NULL`)
	if err != nil {
		return CheckAllResult{}, internalError(err)
	}
	if rows2.Next() {
		_ = rows2.Scan(&withUpdates)
	}
	_ = rows2.Close()
	result := CheckAllResult{Checked: len(items), WithUpdates: withUpdates, Failed: failed}
	_ = s.recordAudit(ctx, actor, "source.check_all", "system", "all", "全部上游来源", "success",
		fmt.Sprintf("已检查 %d 个模块，其中 %d 个有新版本，%d 个失败", result.Checked, result.WithUpdates, result.Failed))
	return result, nil
}

// AcceptModuleCandidate promotes the pending source candidate to accepted.
func (s *Service) AcceptModuleCandidate(ctx context.Context, actor, id string) (ModuleInstance, error) {
	return s.acceptModuleCandidate(ctx, actor, id, "")
}

func (s *Service) acceptModuleCandidate(ctx context.Context, actor, id, expectedVersion string) (ModuleInstance, error) {
	now := formatTime(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	defer func() { _ = tx.Rollback() }()
	row, err := s.loadModuleRowWith(ctx, tx, id, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	if row.CandidateVersionID == "" || (expectedVersion != "" && row.CandidateVersionID != expectedVersion) {
		return ModuleInstance{}, badRequest("NO_CANDIDATE_UPDATE", "当前没有待接受的上游候选版本")
	}
	res, err := tx.ExecContext(ctx, `
UPDATE sources SET accepted_version_id = candidate_version_id, candidate_version_id = NULL, updated_at = ?, checked_at = ?
WHERE id = ? AND candidate_version_id IS NOT NULL AND candidate_version_id <> ''`,
		now, now, row.SourceID)
	if err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ModuleInstance{}, badRequest("NO_CANDIDATE_UPDATE", "当前没有待接受的上游候选版本")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE instances SET revision = revision + 1, updated_at = ? WHERE source_id = ? AND archived_at IS NULL`, now, row.SourceID); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if _, err := s.touchSubscriptionsForSource(ctx, tx, row.SourceID, now, true, actor != "unattended"); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := s.recordAuditWith(ctx, tx, actor, "module.accept_candidate", "module", id, row.Alias, "success", "已更新到最新版本，对应订阅有新改动待发布"); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	if err := tx.Commit(); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	return s.GetModule(ctx, id)
}

// DismissModuleCandidate clears the pending candidate for the module's source.
func (s *Service) DismissModuleCandidate(ctx context.Context, actor, id string) (ModuleInstance, error) {
	row, err := s.loadModuleRow(ctx, id, true)
	if err != nil {
		return ModuleInstance{}, err
	}
	now := formatTime(s.now())
	if _, err := s.db.ExecContext(ctx, `UPDATE sources SET candidate_version_id = NULL, updated_at = ? WHERE id = ?`, now, row.SourceID); err != nil {
		return ModuleInstance{}, internalError(err)
	}
	_ = s.recordAudit(ctx, actor, "module.dismiss_candidate", "module", id, row.Alias, "success", "暂不更新本次检测到的新版本")
	return s.GetModule(ctx, id)
}
