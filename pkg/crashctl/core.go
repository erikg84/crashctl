// Package crashctl provides business logic for Firebase Crashlytics crash analysis.
//
// Data comes from the Crashlytics REST API (firebasecrashlytics.googleapis.com
// v1alpha), the same surface firebase-tools uses for its Crashlytics tools. The
// firebase-tools `crashlytics:issues:*` commands crashctl used to shell out to
// do not exist (firebase-tools 13+), so crashctl no longer runs the firebase CLI.
// All calls are read-only GETs.
package crashctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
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

// MarshalPretty serialises an envelope to indented JSON (without HTML
// escaping, so suggestions keep literal <, > and &).
func MarshalPretty(e Envelope) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// MaxDays is the furthest back the Crashlytics API can query.
const MaxDays = 90

// ---- Result types ----------------------------------------------------------

// FirebaseIssue represents a single Crashlytics issue summary.
type FirebaseIssue struct {
	IssueID    string `json:"issue_id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	ErrorType  string `json:"error_type,omitempty"`
	EventCount int64  `json:"event_count"`
	UserCount  int64  `json:"user_count"`
	LastSeen   string `json:"last_seen,omitempty"` // last-seen app version
	FirstSeen  string `json:"first_seen,omitempty"`
	State      string `json:"state,omitempty"`
	ConsoleURL string `json:"console_url,omitempty"`
}

// FirebaseStackFrame represents one frame in a stack trace.
type FirebaseStackFrame struct {
	Index   int    `json:"index"`
	Symbol  string `json:"symbol"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Addr    string `json:"addr,omitempty"`
	Library string `json:"library,omitempty"`
	Owner   string `json:"owner,omitempty"`
	Blamed  bool   `json:"blamed,omitempty"`
	Blame   string `json:"blame,omitempty"` // filled by BlameFrames
}

// IssueDetail holds full detail for a single crash issue.
type IssueDetail struct {
	IssueID     string               `json:"issue_id"`
	AppID       string               `json:"app_id"`
	Title       string               `json:"title"`
	Subtitle    string               `json:"subtitle,omitempty"`
	ErrorType   string               `json:"error_type,omitempty"`
	State       string               `json:"state,omitempty"`
	EventCount  int64                `json:"event_count"`
	UserCount   int64                `json:"user_count"`
	Days        int                  `json:"days"`
	FirstSeen   string               `json:"first_seen,omitempty"`
	LastSeen    string               `json:"last_seen,omitempty"`
	ConsoleURL  string               `json:"console_url,omitempty"`
	SampleEvent string               `json:"sample_event,omitempty"`
	EventTime   string               `json:"event_time,omitempty"`
	Exception   string               `json:"exception,omitempty"`
	BlameFrame  *FirebaseStackFrame  `json:"blame_frame,omitempty"`
	Stack       []FirebaseStackFrame `json:"stack"`
	Source      string               `json:"source"`
}

// TrendPoint is one data point in a trend series.
type TrendPoint struct {
	Date    string `json:"date"`
	Crashes int64  `json:"crashes"`
	Users   int64  `json:"users"`
}

// TrendResult is the output of the trend command.
type TrendResult struct {
	IssueID    string       `json:"issue_id,omitempty"`
	AppID      string       `json:"app_id,omitempty"`
	Days       int          `json:"days"`
	ErrorTypes []string     `json:"error_types,omitempty"`
	Points     []TrendPoint `json:"points"`
	Note       string       `json:"note,omitempty"`
	Source     string       `json:"source"`
}

// BlameResult is the output of the blame command.
type BlameResult struct {
	IssueID string               `json:"issue_id"`
	RepoDir string               `json:"repo_dir"`
	Frames  []FirebaseStackFrame `json:"frames"`
}

// TopResult is the output of the top command.
type TopResult struct {
	AppID             string          `json:"app_id"`
	Alias             string          `json:"alias,omitempty"`
	Project           string          `json:"project,omitempty"`
	Limit             int             `json:"limit"`
	Days              int             `json:"days"`
	ErrorTypes        []string        `json:"error_types,omitempty"`
	TotalUsers        int64           `json:"total_users,omitempty"`
	TotalSessions     int64           `json:"total_sessions,omitempty"`
	CrashFreeUsersPct float64         `json:"crash_free_users_percent,omitempty"`
	Issues            []FirebaseIssue `json:"issues"`
	Source            string          `json:"source"`
}

// ---- Service ---------------------------------------------------------------

// Service runs crashctl queries against a Client.
type Service struct {
	Client *Client
	Now    func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ValidateDays checks a --days value against the API's 90-day window.
func ValidateDays(days int) error {
	if days < 1 || days > MaxDays {
		return &CodedError{Code: CodeUsage, Message: fmt.Sprintf("--days must be between 1 and %d (got %d)", MaxDays, days), Suggestion: "the Crashlytics API only serves the last 90 days"}
	}
	return nil
}

// ParseErrorTypes turns a --type value (all, fatal, non_fatal, anr, comma
// separated) into API error types. "all" or "" means no filter.
func ParseErrorTypes(v string) ([]string, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" || v == "all" {
		return nil, nil
	}
	var out []string
	for _, p := range strings.Split(v, ",") {
		switch strings.ReplaceAll(strings.TrimSpace(p), "-", "_") {
		case "fatal", "crash", "crashes":
			out = append(out, "FATAL")
		case "non_fatal", "nonfatal":
			out = append(out, "NON_FATAL")
		case "anr":
			out = append(out, "ANR")
		default:
			return nil, &CodedError{Code: CodeUsage, Message: fmt.Sprintf("unknown --type %q", p), Suggestion: "use all, fatal, non_fatal, anr (comma separated)"}
		}
	}
	return out, nil
}

func (s *Service) window(days int) (time.Time, time.Time) {
	end := s.now()
	return end.AddDate(0, 0, -days), end
}

// FetchTopIssues returns the top issues for the target over the last `days`.
func (s *Service) FetchTopIssues(ctx context.Context, t Target, limit, days int, errorTypes []string) (TopResult, error) {
	if limit < 1 {
		limit = 10
	}
	if err := ValidateDays(days); err != nil {
		return TopResult{}, err
	}
	start, end := s.window(days)
	rep, err := s.Client.TopIssuesReport(ctx, t.AppID, Filter{Start: start, End: end, ErrorTypes: errorTypes}, limit, "")
	if err != nil {
		return TopResult{}, err
	}
	res := TopResult{AppID: t.AppID, Alias: t.Alias, Project: t.ProjectID, Limit: limit, Days: days, ErrorTypes: errorTypes, Issues: []FirebaseIssue{}, Source: DataSource}
	for _, g := range rep.Groups {
		if len(res.Issues) >= limit {
			break
		}
		iss := FirebaseIssue{}
		if g.Issue != nil {
			iss = issueFromAPI(*g.Issue)
		}
		if len(g.Metrics) > 0 {
			m := g.Metrics[0]
			iss.EventCount = int64(m.EventsCount)
			iss.UserCount = m.Users()
			if int64(m.TotalUsersCount) > res.TotalUsers {
				res.TotalUsers = int64(m.TotalUsersCount)
				res.TotalSessions = int64(m.TotalSessionsCount)
				res.CrashFreeUsersPct = m.CrashFreeUsersPercentage
			}
		}
		res.Issues = append(res.Issues, iss)
	}
	return res, nil
}

func issueFromAPI(a APIIssue) FirebaseIssue {
	return FirebaseIssue{
		IssueID:    a.ID,
		Title:      a.Title,
		Subtitle:   a.Subtitle,
		ErrorType:  a.ErrorType,
		LastSeen:   a.LastSeenVer,
		FirstSeen:  a.FirstSeenVer,
		State:      a.State,
		ConsoleURL: a.URI,
	}
}

func frameFromAPI(i int, f APIFrame) FirebaseStackFrame {
	return FirebaseStackFrame{Index: i, Symbol: f.Symbol, File: f.File, Line: int(f.Line), Addr: string(f.Address), Library: f.Library, Owner: f.Owner, Blamed: f.Blamed}
}

func framesFromAPI(in []APIFrame) []FirebaseStackFrame {
	out := make([]FirebaseStackFrame, 0, len(in))
	for i, f := range in {
		out = append(out, frameFromAPI(i, f))
	}
	return out
}

// stackFromEvent picks the most useful stack: the blamed/first top-level
// exception, else the crashed/blamed thread, else the first error record.
func stackFromEvent(ev APIEvent) ([]FirebaseStackFrame, string) {
	if len(ev.Exceptions) > 0 {
		pick := ev.Exceptions[0]
		for _, e := range ev.Exceptions {
			if e.Blamed {
				pick = e
				break
			}
		}
		label := strings.TrimSpace(strings.TrimSpace(pick.Type + ": " + pick.ExceptionMessage))
		if pick.Type == "" {
			label = strings.TrimSpace(pick.Title + " " + pick.Subtitle)
		}
		return framesFromAPI(pick.Frames), label
	}
	for _, th := range ev.Threads {
		if th.Crashed || th.Blamed {
			return framesFromAPI(th.Frames), "thread " + th.Name
		}
	}
	if len(ev.Errors) > 0 {
		return framesFromAPI(ev.Errors[0].Frames), ev.Errors[0].Title
	}
	if len(ev.Threads) > 0 {
		return framesFromAPI(ev.Threads[0].Frames), "thread " + ev.Threads[0].Name
	}
	return []FirebaseStackFrame{}, ""
}

// FetchIssueDetail returns issue metadata, counts over `days` and the stack of
// the most recent event.
func (s *Service) FetchIssueDetail(ctx context.Context, t Target, issueID string, days int) (IssueDetail, error) {
	if strings.TrimSpace(issueID) == "" {
		return IssueDetail{}, &CodedError{Code: CodeUsage, Message: "--issue is required", Suggestion: "pass --issue <ISSUE_ID> (from `crashctl top`)"}
	}
	if err := ValidateDays(days); err != nil {
		return IssueDetail{}, err
	}
	is, err := s.Client.GetIssue(ctx, t.AppID, issueID)
	if err != nil {
		return IssueDetail{}, err
	}
	d := IssueDetail{
		IssueID: issueID, AppID: t.AppID, Title: is.Title, Subtitle: is.Subtitle, ErrorType: is.ErrorType,
		State: is.State, FirstSeen: is.FirstSeenVer, LastSeen: is.LastSeenVer, ConsoleURL: is.URI,
		SampleEvent: is.SampleEvent, Days: days, Stack: []FirebaseStackFrame{}, Source: DataSource,
	}
	if is.ID != "" {
		d.IssueID = is.ID
	}
	start, end := s.window(days)
	ev, users, err := s.sumReport(ctx, t.AppID, Filter{Start: start, End: end, IssueID: d.IssueID})
	if err != nil {
		return IssueDetail{}, err
	}
	d.EventCount, d.UserCount = ev, users
	evs, err := s.Client.ListEvents(ctx, t.AppID, Filter{Start: start, End: end, IssueID: d.IssueID}, 1)
	if err != nil {
		return IssueDetail{}, err
	}
	if len(evs.Events) == 0 && d.SampleEvent != "" {
		// No event inside the window: fall back to the issue's sample event.
		if sample, err := s.Client.BatchGetEvents(ctx, t.AppID, []string{d.SampleEvent}); err == nil {
			evs = sample
		}
	}
	if len(evs.Events) > 0 {
		ev := evs.Events[0]
		d.EventTime = ev.EventTime
		d.Stack, d.Exception = stackFromEvent(ev)
		if ev.BlameFrame != nil {
			bf := frameFromAPI(-1, *ev.BlameFrame)
			d.BlameFrame = &bf
		}
	}
	return d, nil
}

// trendPageSize/trendMaxPages bound the per-day topIssues scan.
const (
	trendPageSize = 100
	trendMaxPages = 5
)

// sumReport sums events and impacted users over all groups of the report for
// f: topVariants when f.IssueID is set, else topIssues. Users are summed per
// group, so a user in several groups is counted more than once.
func (s *Service) sumReport(ctx context.Context, appID string, f Filter) (int64, int64, error) {
	var events, users int64
	token := ""
	for page := 0; page < trendMaxPages; page++ {
		var rep APIReport
		var err error
		if f.IssueID != "" {
			rep, err = s.Client.IssueReport(ctx, appID, f, trendPageSize, token)
		} else {
			rep, err = s.Client.TopIssuesReport(ctx, appID, f, trendPageSize, token)
		}
		if err != nil {
			return 0, 0, err
		}
		for _, g := range rep.Groups {
			if len(g.Metrics) > 0 {
				events += int64(g.Metrics[0].EventsCount)
				users += g.Metrics[0].Users()
			}
		}
		if rep.NextPageToken == "" {
			break
		}
		token = rep.NextPageToken
	}
	return events, users, nil
}

// FetchTrend returns per-day event and impacted-user counts (UTC days, oldest
// first). Each day is one topIssues query; app-level users are the sum of
// per-issue impacted users, so a user hit by two issues counts twice.
func (s *Service) FetchTrend(ctx context.Context, t Target, issueID string, days int, errorTypes []string) (TrendResult, error) {
	if err := ValidateDays(days); err != nil {
		return TrendResult{}, err
	}
	tr := TrendResult{AppID: t.AppID, IssueID: issueID, Days: days, ErrorTypes: errorTypes, Points: []TrendPoint{}, Source: DataSource,
		Note: "UTC days; users is the sum of per-issue (or per-variant) impacted users, so a user hit by several issues is counted more than once"}
	now := s.now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for i := days - 1; i >= 0; i-- {
		dayStart := today.AddDate(0, 0, -i)
		dayEnd := dayStart.AddDate(0, 0, 1)
		if dayEnd.After(now) {
			dayEnd = now
		}
		if i == days-1 && dayStart.Before(now.AddDate(0, 0, -MaxDays)) {
			dayStart = now.AddDate(0, 0, -MaxDays).Add(time.Minute)
		}
		ev, users, err := s.sumReport(ctx, t.AppID, Filter{Start: dayStart, End: dayEnd, IssueID: issueID, ErrorTypes: errorTypes})
		if err != nil {
			return TrendResult{}, err
		}
		tr.Points = append(tr.Points, TrendPoint{Date: dayStart.Format("2006-01-02"), Crashes: ev, Users: users})
	}
	return tr, nil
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
		result[i].Blame = gitBlame(repoDir, f.File, f.Line)
	}
	return result
}

// gitBlame runs git blame on a specific line of a file. Crashlytics reports
// bare file names (e.g. "MainActivity.kt"), so the file is located in the repo
// with `git ls-files` first.
func gitBlame(repoDir, file string, line int) string {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "git not found"
	}
	path := file
	if !strings.Contains(file, "/") {
		out, err := exec.Command(gitPath, "-C", repoDir, "ls-files", "--", "*/"+file, file).Output()
		if err == nil {
			matches := strings.Fields(strings.TrimSpace(string(out)))
			if len(matches) == 1 {
				path = matches[0]
			} else if len(matches) > 1 {
				return fmt.Sprintf("ambiguous: %d files named %s", len(matches), file)
			}
		}
	}
	args := []string{"-C", repoDir, "blame", "-L", fmt.Sprintf("%d,%d", line, line), "--porcelain", "--", path}
	out, err := exec.Command(gitPath, args...).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("blame error: %s", strings.TrimSpace(string(out)))
	}
	return parseBlameOutput(string(out))
}

// parseBlameOutput extracts "author: summary" from porcelain output.
func parseBlameOutput(raw string) string {
	author, summary := "", ""
	for _, l := range strings.Split(raw, "\n") {
		if strings.HasPrefix(l, "author ") && author == "" {
			author = strings.TrimPrefix(l, "author ")
		}
		if strings.HasPrefix(l, "summary ") && summary == "" {
			summary = strings.TrimPrefix(l, "summary ")
		}
	}
	if author == "" {
		return "no blame info"
	}
	if summary != "" {
		return fmt.Sprintf("%s: %s", author, summary)
	}
	return author
}

// RunBlame fetches issue detail and annotates frames with git blame.
func (s *Service) RunBlame(ctx context.Context, t Target, issueID, repoDir string) (BlameResult, error) {
	detail, err := s.FetchIssueDetail(ctx, t, issueID, 7)
	if err != nil {
		return BlameResult{}, err
	}
	return BlameResult{IssueID: detail.IssueID, RepoDir: repoDir, Frames: BlameFrames(repoDir, detail.Stack)}, nil
}

// ---- Diag ------------------------------------------------------------------

// ToolCheck holds availability info for a single external tool.
type ToolCheck struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Required  bool   `json:"required"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Code      string `json:"code,omitempty"`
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
	Tools       []ToolCheck  `json:"tools"`
	EnvVars     []EnvCheck   `json:"env_vars"`
	Credentials *Credentials `json:"credentials,omitempty"`
	CredError   *AppError    `json:"credentials_error,omitempty"`
	AppsFile    string       `json:"apps_file"`
	Apps        []string     `json:"apps"`
	DataSource  string       `json:"data_source"`
	APIBase     string       `json:"api_base"`
	Ready       bool         `json:"ready"`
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
	if lookupEnv(name) == "" {
		return EnvCheck{Name: name, Set: false, Error: "not set or empty"}
	}
	return EnvCheck{Name: name, Set: true}
}

// lookupEnv is a variable so tests can override it.
var lookupEnv = os.Getenv

// RunDiag checks tools, credentials and the app registry. It does not call
// the network. Ready means git is present and credentials were found.
func RunDiag() DiagResult {
	git := CheckTool("git", []string{"--version"})
	git.Required = true
	fb := CheckTool("firebase", []string{"--version"})
	fb.Code = CodeUnsupportedFirebaseCLI
	fb.Error = "not used: firebase-tools has no crashlytics:issues:* commands; crashctl calls the Crashlytics REST API directly"
	envs := []EnvCheck{}
	for _, n := range append(append([]string{}, CredentialEnvVars...), AppsFileEnv, "FIREBASE_PROJECT_ID") {
		envs = append(envs, CheckEnvVar(n))
	}
	res := DiagResult{Tools: []ToolCheck{git, fb}, EnvVars: envs, DataSource: DataSource, APIBase: DefaultAPIBase}
	if b := lookupEnv("CRASHCTL_API_BASE"); b != "" {
		res.APIBase = b
	}
	creds, err := FindCredentials(lookupEnv, nil)
	if err != nil {
		ce := AsCoded(err, CodeMissingCredentials, "")
		res.CredError = &AppError{Code: ce.Code, Message: ce.Message, Suggestion: ce.Suggestion}
	} else {
		res.Credentials = creds
	}
	res.AppsFile = AppsFilePath(lookupEnv)
	reg, rerr := LoadRegistry(res.AppsFile)
	res.Apps = reg.Aliases()
	if rerr != nil {
		res.Apps = []string{}
	}
	res.Ready = git.Available && res.Credentials != nil && rerr == nil
	return res
}
