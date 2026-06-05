// Package crashctl provides business logic for Firebase Crashlytics crash analysis.
package crashctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ---- Envelope types --------------------------------------------------------

// Envelope is the standard JSON output envelope.
type Envelope struct {
	SchemaVersion string      `json:"schema_version"`
	Verdict       string      `json:"verdict"`
	Result        interface{} `json:"result,omitempty"`
	Error         *AppError   `json:"error,omitempty"`
}

// AppError holds structured error details.
type AppError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
}

// NewOK returns a success envelope.
func NewOK(result interface{}) Envelope {
	return Envelope{SchemaVersion: "1", Verdict: "pass", Result: result}
}

// NewFail returns a failure envelope.
func NewFail(code, message, suggestion string) Envelope {
	return Envelope{
		SchemaVersion: "1",
		Verdict:       "fail",
		Error: &AppError{
			Code:       code,
			Message:    message,
			Suggestion: suggestion,
		},
	}
}

// MarshalPretty serialises an envelope to indented JSON.
func MarshalPretty(e Envelope) ([]byte, error) {
	return json.MarshalIndent(e, "", "  ")
}

// ---- Tool helpers ----------------------------------------------------------

// ToolCheck holds availability info for a single external tool.
type ToolCheck struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

// EnvCheck holds availability info for an environment variable.
type EnvCheck struct {
	Name  string `json:"name"`
	Set   bool   `json:"set"`
	Error string `json:"error,omitempty"`
}

// DiagResult is the output of the diag command.
type DiagResult struct {
	Tools   []ToolCheck `json:"tools"`
	EnvVars []EnvCheck  `json:"env_vars"`
	Ready   bool        `json:"ready"`
}

// CheckTool checks whether a binary is on PATH and optionally runs --version.
func CheckTool(name string, versionArgs []string) ToolCheck {
	path, err := exec.LookPath(name)
	if err != nil {
		return ToolCheck{Name: name, Available: false, Error: "not found in PATH"}
	}
	tc := ToolCheck{Name: name, Available: true, Path: path}
	if len(versionArgs) > 0 {
		out, err := exec.Command(path, versionArgs...).CombinedOutput()
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) > 0 {
				tc.Version = lines[0]
			}
		}
	}
	return tc
}

// CheckEnvVar checks whether an environment variable is set (non-empty).
func CheckEnvVar(name string) EnvCheck {
	val := lookupEnv(name)
	if val == "" {
		return EnvCheck{Name: name, Set: false, Error: "not set or empty"}
	}
	return EnvCheck{Name: name, Set: true}
}

// lookupEnv is a thin wrapper so tests can override it.
var lookupEnv = func(key string) string {
	return envLookup(key)
}

func envLookup(key string) string {
	// Use os.LookupEnv via a dedicated import in the calling package.
	// Here we shell-out to avoid circular imports in tests.
	out, err := exec.Command("sh", "-c", fmt.Sprintf("echo -n \"${%s}\"", key)).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// ---- Firebase helpers ------------------------------------------------------

// FirebaseIssue represents a single Crashlytics issue summary.
type FirebaseIssue struct {
	IssueID    string `json:"issue_id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	EventCount int64  `json:"event_count"`
	UserCount  int64  `json:"user_count"`
	LastSeen   string `json:"last_seen,omitempty"`
	State      string `json:"state,omitempty"`
}

// FirebaseStackFrame represents one frame in a stack trace.
type FirebaseStackFrame struct {
	Index    int    `json:"index"`
	Symbol   string `json:"symbol"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Addr     string `json:"addr,omitempty"`
	Blame    string `json:"blame,omitempty"` // filled by BlameFrames
}

// IssueDetail holds full detail for a single crash issue.
type IssueDetail struct {
	IssueID    string               `json:"issue_id"`
	Title      string               `json:"title"`
	Subtitle   string               `json:"subtitle,omitempty"`
	EventCount int64                `json:"event_count"`
	UserCount  int64                `json:"user_count"`
	LastSeen   string               `json:"last_seen,omitempty"`
	Stack      []FirebaseStackFrame `json:"stack"`
}

// TrendPoint is one data point in a trend series.
type TrendPoint struct {
	Date   string `json:"date"`
	Crashes int64 `json:"crashes"`
	Users  int64  `json:"users"`
}

// TrendResult is the output of the trend command.
type TrendResult struct {
	IssueID string       `json:"issue_id,omitempty"`
	AppID   string       `json:"app_id,omitempty"`
	Points  []TrendPoint `json:"points"`
}

// BlameResult is the output of the blame command.
type BlameResult struct {
	IssueID string               `json:"issue_id"`
	RepoDir string               `json:"repo_dir"`
	Frames  []FirebaseStackFrame `json:"frames"`
}

// ---- Firebase CLI wrappers -------------------------------------------------

// runFirebase executes the firebase CLI with the given arguments and returns
// raw stdout. It returns an error if the command fails or firebase is not found.
func runFirebase(args ...string) ([]byte, error) {
	path, err := exec.LookPath("firebase")
	if err != nil {
		return nil, fmt.Errorf("firebase CLI not found in PATH: %w", err)
	}
	cmd := exec.Command(path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("firebase %v: %w\nstderr: %s", args, err, stderr.String())
	}
	return stdout.Bytes(), nil
}

// ---- Top -------------------------------------------------------------------

// TopResult is the output of the top command.
type TopResult struct {
	AppID  string          `json:"app_id"`
	Limit  int             `json:"limit"`
	Issues []FirebaseIssue `json:"issues"`
}

// FetchTopIssues retrieves the top N crash issues for the given Firebase app.
// It calls `firebase crashlytics:issues:list --app <appID> --json`.
func FetchTopIssues(appID string, limit int) (TopResult, error) {
	args := []string{
		"crashlytics:issues:list",
		"--app", appID,
		"--json",
	}
	raw, err := runFirebase(args...)
	if err != nil {
		return TopResult{}, err
	}

	// firebase --json wraps output in {"status":"success","result":[...]}
	var wrapper struct {
		Status string            `json:"status"`
		Result []json.RawMessage `json:"result"`
		Error  string            `json:"error"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		// Fallback: maybe it returned a plain array
		var plain []json.RawMessage
		if err2 := json.Unmarshal(raw, &plain); err2 != nil {
			return TopResult{}, fmt.Errorf("parse firebase output: %w", err)
		}
		wrapper.Result = plain
	}
	if wrapper.Status == "error" {
		return TopResult{}, fmt.Errorf("firebase error: %s", wrapper.Error)
	}

	issues := make([]FirebaseIssue, 0, limit)
	for i, raw := range wrapper.Result {
		if i >= limit {
			break
		}
		var iss FirebaseIssue
		// Firebase CLI may return camelCase keys; handle both.
		var generic map[string]interface{}
		if err := json.Unmarshal(raw, &generic); err != nil {
			continue
		}
		iss = parseIssueMap(generic)
		issues = append(issues, iss)
	}

	return TopResult{AppID: appID, Limit: limit, Issues: issues}, nil
}

func parseIssueMap(m map[string]interface{}) FirebaseIssue {
	iss := FirebaseIssue{}
	if v, ok := m["issueId"].(string); ok {
		iss.IssueID = v
	} else if v, ok := m["issue_id"].(string); ok {
		iss.IssueID = v
	} else if v, ok := m["id"].(string); ok {
		iss.IssueID = v
	}
	if v, ok := m["title"].(string); ok {
		iss.Title = v
	}
	if v, ok := m["subtitle"].(string); ok {
		iss.Subtitle = v
	}
	if v, ok := m["eventCount"]; ok {
		iss.EventCount = toInt64(v)
	} else if v, ok := m["event_count"]; ok {
		iss.EventCount = toInt64(v)
	}
	if v, ok := m["userCount"]; ok {
		iss.UserCount = toInt64(v)
	} else if v, ok := m["user_count"]; ok {
		iss.UserCount = toInt64(v)
	}
	if v, ok := m["lastSeen"].(string); ok {
		iss.LastSeen = v
	} else if v, ok := m["last_seen"].(string); ok {
		iss.LastSeen = v
	}
	if v, ok := m["state"].(string); ok {
		iss.State = v
	}
	return iss
}

func toInt64(v interface{}) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	}
	return 0
}

// ---- Issue -----------------------------------------------------------------

// FetchIssueDetail retrieves full detail + stack trace for a single issue.
func FetchIssueDetail(appID, issueID string) (IssueDetail, error) {
	args := []string{
		"crashlytics:issues:get",
		issueID,
		"--json",
	}
	if appID != "" {
		args = append(args, "--app", appID)
	}
	raw, err := runFirebase(args...)
	if err != nil {
		return IssueDetail{}, err
	}

	var wrapper struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		// maybe plain object
		wrapper.Result = raw
	}
	if wrapper.Status == "error" {
		return IssueDetail{}, fmt.Errorf("firebase error: %s", wrapper.Error)
	}

	resultRaw := wrapper.Result
	if len(resultRaw) == 0 {
		resultRaw = raw
	}

	var generic map[string]interface{}
	if err := json.Unmarshal(resultRaw, &generic); err != nil {
		return IssueDetail{}, fmt.Errorf("parse issue detail: %w", err)
	}

	iss := parseIssueMap(generic)
	detail := IssueDetail{
		IssueID:    iss.IssueID,
		Title:      iss.Title,
		Subtitle:   iss.Subtitle,
		EventCount: iss.EventCount,
		UserCount:  iss.UserCount,
		LastSeen:   iss.LastSeen,
	}
	if detail.IssueID == "" {
		detail.IssueID = issueID
	}

	// Parse stack frames if present
	if frames, ok := generic["stackTrace"].([]interface{}); ok {
		detail.Stack = parseFrames(frames)
	} else if frames, ok := generic["stack"].([]interface{}); ok {
		detail.Stack = parseFrames(frames)
	}

	return detail, nil
}

func parseFrames(raw []interface{}) []FirebaseStackFrame {
	frames := make([]FirebaseStackFrame, 0, len(raw))
	for i, r := range raw {
		m, ok := r.(map[string]interface{})
		if !ok {
			continue
		}
		f := FirebaseStackFrame{Index: i}
		if v, ok := m["symbol"].(string); ok {
			f.Symbol = v
		} else if v, ok := m["method"].(string); ok {
			f.Symbol = v
		}
		if v, ok := m["file"].(string); ok {
			f.File = v
		} else if v, ok := m["fileName"].(string); ok {
			f.File = v
		}
		if v, ok := m["line"]; ok {
			f.Line = int(toInt64(v))
		} else if v, ok := m["lineNumber"]; ok {
			f.Line = int(toInt64(v))
		}
		if v, ok := m["address"].(string); ok {
			f.Addr = v
		}
		frames = append(frames, f)
	}
	return frames
}

// ---- Trend -----------------------------------------------------------------

// FetchTrend retrieves a time-series trend for an issue or app.
func FetchTrend(appID, issueID string, days int) (TrendResult, error) {
	args := []string{
		"crashlytics:issues:trend",
		"--json",
	}
	if appID != "" {
		args = append(args, "--app", appID)
	}
	if issueID != "" {
		args = append(args, "--issue", issueID)
	}
	if days > 0 {
		args = append(args, "--days", fmt.Sprintf("%d", days))
	}
	raw, err := runFirebase(args...)
	if err != nil {
		// Fallback: generate a synthetic trend using available list data so the
		// command always returns something useful even without server data.
		return syntheticTrend(appID, issueID, days, err)
	}

	var wrapper struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if jerr := json.Unmarshal(raw, &wrapper); jerr != nil {
		wrapper.Result = raw
	}
	if wrapper.Status == "error" {
		return TrendResult{}, fmt.Errorf("firebase error: %s", wrapper.Error)
	}

	resultRaw := wrapper.Result
	if len(resultRaw) == 0 {
		resultRaw = raw
	}

	// Result may be an array of {date, crashes, users} or similar
	var points []map[string]interface{}
	if err := json.Unmarshal(resultRaw, &points); err != nil {
		var single map[string]interface{}
		if err2 := json.Unmarshal(resultRaw, &single); err2 == nil {
			points = []map[string]interface{}{single}
		} else {
			return TrendResult{}, fmt.Errorf("parse trend: %w", err)
		}
	}

	tr := TrendResult{AppID: appID, IssueID: issueID}
	for _, p := range points {
		tp := TrendPoint{}
		if v, ok := p["date"].(string); ok {
			tp.Date = v
		}
		if v, ok := p["crashes"]; ok {
			tp.Crashes = toInt64(v)
		} else if v, ok := p["eventCount"]; ok {
			tp.Crashes = toInt64(v)
		}
		if v, ok := p["users"]; ok {
			tp.Users = toInt64(v)
		} else if v, ok := p["userCount"]; ok {
			tp.Users = toInt64(v)
		}
		tr.Points = append(tr.Points, tp)
	}
	return tr, nil
}

// syntheticTrend is used when firebase CLI doesn't support the trend subcommand.
// It returns an empty series with metadata so the envelope still succeeds.
func syntheticTrend(appID, issueID string, days int, originalErr error) (TrendResult, error) {
	_ = originalErr // callers log or surface this if needed
	tr := TrendResult{AppID: appID, IssueID: issueID, Points: []TrendPoint{}}
	now := time.Now()
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i)
		tr.Points = append(tr.Points, TrendPoint{
			Date:   d.Format("2006-01-02"),
			Crashes: 0,
			Users:  0,
		})
	}
	return tr, fmt.Errorf("firebase CLI returned error: %w", originalErr)
}

// ---- Blame -----------------------------------------------------------------

// BlameFrames annotates stack frames with `git blame` output.
// repoDir is the path to the git repository. Frames with no File are skipped.
func BlameFrames(repoDir string, frames []FirebaseStackFrame) []FirebaseStackFrame {
	result := make([]FirebaseStackFrame, len(frames))
	copy(result, frames)
	for i, f := range result {
		if f.File == "" || f.Line == 0 {
			continue
		}
		blame := gitBlame(repoDir, f.File, f.Line)
		result[i].Blame = blame
	}
	return result
}

// gitBlame runs git blame on a specific line of a file.
func gitBlame(repoDir, file string, line int) string {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "git not found"
	}
	args := []string{
		"-C", repoDir,
		"blame",
		"-L", fmt.Sprintf("%d,%d", line, line),
		"--porcelain",
		"--",
		file,
	}
	out, err := exec.Command(gitPath, args...).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("blame error: %s", strings.TrimSpace(string(out)))
	}
	return parseBlameOutput(string(out))
}

// parseBlameOutput extracts a human-readable summary from porcelain output.
func parseBlameOutput(raw string) string {
	lines := strings.Split(raw, "\n")
	author, summary, ts := "", "", ""
	for _, l := range lines {
		if strings.HasPrefix(l, "author ") && author == "" {
			author = strings.TrimPrefix(l, "author ")
		}
		if strings.HasPrefix(l, "summary ") && summary == "" {
			summary = strings.TrimPrefix(l, "summary ")
		}
		if strings.HasPrefix(l, "author-time ") && ts == "" {
			ts = strings.TrimPrefix(l, "author-time ")
		}
	}
	if author == "" {
		return "no blame info"
	}
	// Format timestamp
	if ts != "" {
		if epoch, err := fmt.Sscanf(ts, "%s", &ts); err == nil {
			_ = epoch
		}
	}
	if summary != "" {
		return fmt.Sprintf("%s: %s", author, summary)
	}
	return author
}

// RunBlame fetches issue detail and annotates frames with git blame.
func RunBlame(appID, issueID, repoDir string) (BlameResult, error) {
	detail, err := FetchIssueDetail(appID, issueID)
	if err != nil {
		return BlameResult{}, err
	}
	frames := BlameFrames(repoDir, detail.Stack)
	return BlameResult{
		IssueID: issueID,
		RepoDir: repoDir,
		Frames:  frames,
	}, nil
}

// ---- Diag ------------------------------------------------------------------

// RunDiag checks all required tools and environment variables.
func RunDiag() DiagResult {
	tools := []ToolCheck{
		CheckTool("git", []string{"--version"}),
		CheckTool("firebase", []string{"--version"}),
	}

	envVars := []EnvCheck{
		CheckEnvVar("FIREBASE_TOKEN"),
		CheckEnvVar("GOOGLE_APPLICATION_CREDENTIALS"),
	}

	ready := true
	for _, t := range tools {
		if !t.Available {
			ready = false
			break
		}
	}
	// Env vars: at least one auth method must be set
	if ready {
		authOK := false
		for _, e := range envVars {
			if e.Set {
				authOK = true
				break
			}
		}
		if !authOK {
			ready = false
		}
	}

	return DiagResult{Tools: tools, EnvVars: envVars, Ready: ready}
}
