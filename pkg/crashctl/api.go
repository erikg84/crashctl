package crashctl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultAPIBase is the Crashlytics REST API origin plus version. This is the
// surface firebase-tools itself uses for its Crashlytics tools
// (lib/crashlytics/utils.js: firebasecrashlytics.googleapis.com, v1alpha).
// CRASHCTL_API_BASE overrides it (tests, proxies).
const DefaultAPIBase = "https://firebasecrashlytics.googleapis.com/v1alpha"

// DataSource names the data path in results.
const DataSource = "crashlytics_rest_v1alpha"

// Client is a read-only Crashlytics REST client. It only ever issues GET.
type Client struct {
	Base         string
	HTTP         *http.Client
	Creds        *Credentials
	QuotaProject string // sent as x-goog-user-project for end-user credentials
}

// NewClient builds a client with the default base URL (or CRASHCTL_API_BASE).
func NewClient(creds *Credentials, quotaProject string) *Client {
	base := os.Getenv("CRASHCTL_API_BASE")
	if base == "" {
		base = DefaultAPIBase
	}
	return &Client{Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second}, Creds: creds, QuotaProject: quotaProject}
}

// Filter mirrors the Crashlytics event filter query parameters.
type Filter struct {
	Start      time.Time
	End        time.Time
	IssueID    string
	ErrorTypes []string // FATAL, NON_FATAL, ANR
}

func (f Filter) values() url.Values {
	v := url.Values{}
	if !f.Start.IsZero() {
		v.Set("filter.interval.start_time", f.Start.UTC().Format(time.RFC3339))
	}
	if !f.End.IsZero() {
		v.Set("filter.interval.end_time", f.End.UTC().Format(time.RFC3339))
	}
	if f.IssueID != "" {
		v.Set("filter.issue.id", f.IssueID)
	}
	for _, t := range f.ErrorTypes {
		v.Add("filter.issue.error_types", t)
	}
	return v
}

// ProjectNumberFromAppID extracts the project number from a Firebase App ID
// ("1:<number>:<platform>:<hex>").
func ProjectNumberFromAppID(appID string) (string, error) {
	parts := strings.Split(appID, ":")
	if len(parts) < 4 || parts[1] == "" {
		return "", &CodedError{Code: CodeUsage, Message: fmt.Sprintf("%q is not a Firebase App ID", appID), Suggestion: "pass --app 1:<project_number>:<android|ios>:<id> or a registered alias"}
	}
	return parts[1], nil
}

// IsFirebaseAppID reports whether s looks like a Firebase App ID.
func IsFirebaseAppID(s string) bool {
	parts := strings.Split(s, ":")
	return len(parts) >= 4 && parts[0] != "" && parts[1] != "" && (parts[2] == "android" || parts[2] == "ios" || parts[2] == "web")
}

func (c *Client) appPath(appID string) (string, error) {
	num, err := ProjectNumberFromAppID(appID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("/projects/%s/apps/%s", num, appID), nil
}

// get performs a GET and decodes JSON into out, mapping Google API errors to
// stable codes.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	u := c.Base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	tok, err := c.Creds.Token(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if c.Creds.IsUser() && c.QuotaProject != "" {
		req.Header.Set("x-goog-user-project", c.QuotaProject)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &CodedError{Code: CodeAPIError, Message: "Crashlytics API request failed: " + err.Error(), Suggestion: "check network access to firebasecrashlytics.googleapis.com"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		return c.mapAPIError(resp.StatusCode, body, path)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &CodedError{Code: CodeAPIError, Message: "cannot parse Crashlytics response: " + err.Error(), Suggestion: "rerun; if it persists the v1alpha response shape changed"}
	}
	return nil
}

type googleErr struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
		Details []struct {
			Type     string            `json:"@type"`
			Reason   string            `json:"reason"`
			Metadata map[string]string `json:"metadata"`
		} `json:"details"`
	} `json:"error"`
}

func (c *Client) mapAPIError(status int, body []byte, path string) error {
	var ge googleErr
	_ = json.Unmarshal(body, &ge)
	msg := ge.Error.Message
	if msg == "" {
		msg = strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
	}
	reason := ""
	meta := map[string]string{}
	for _, d := range ge.Error.Details {
		if d.Reason != "" {
			reason = d.Reason
			meta = d.Metadata
		}
	}
	full := fmt.Sprintf("Crashlytics API HTTP %d %s: %s", status, ge.Error.Status, msg)
	switch {
	case reason == "SERVICE_DISABLED" || strings.Contains(msg, "has not been used in project") || strings.Contains(msg, "is disabled"):
		proj := strings.TrimPrefix(meta["consumer"], "projects/")
		if proj == "" {
			proj = c.projectHint()
		}
		return &CodedError{Code: CodeHumanActionRequired, Message: full,
			Suggestion: fmt.Sprintf("enable the API: `gcloud services enable firebasecrashlytics.googleapis.com --project %s` (or open https://console.developers.google.com/apis/api/firebasecrashlytics.googleapis.com/overview?project=%s), wait a few minutes, retry", proj, proj)}
	case status == http.StatusUnauthorized:
		return &CodedError{Code: CodeAuthFailed, Message: full, Suggestion: "the access token was rejected; check the credentials file or rerun `gcloud auth application-default login`"}
	case status == http.StatusForbidden:
		member := "user:<your-account>"
		if c.Creds != nil && c.Creds.Principal != "" {
			member = "serviceAccount:" + c.Creds.Principal
		}
		return &CodedError{Code: CodeHumanActionRequired, Message: full,
			Suggestion: fmt.Sprintf("grant the Firebase Crashlytics Viewer role on the app's project, then retry: `gcloud projects add-iam-policy-binding %s --member=%s --role=roles/firebasecrashlytics.viewer` (or Firebase console > Project settings > Users and permissions). Alternatively use credentials that already have access (e.g. unset GOOGLE_APPLICATION_CREDENTIALS/PLAY_KEY_FILE to fall back to gcloud application-default credentials)", c.projectHint(), member)}
	case status == http.StatusNotFound:
		return &CodedError{Code: CodeNotFound, Message: full, Suggestion: "check the Firebase App ID / issue ID; the app must have Crashlytics enabled and have sent at least one report"}
	case status == http.StatusBadRequest:
		return &CodedError{Code: CodeAPIError, Message: full, Suggestion: "the request was rejected; the time window must be within the last 90 days"}
	case status == http.StatusTooManyRequests:
		return &CodedError{Code: CodeAPIError, Message: full, Suggestion: "rate limited; retry later"}
	}
	return &CodedError{Code: CodeAPIError, Message: full + " (" + path + ")", Suggestion: "retry; if it persists check https://status.firebase.google.com"}
}

func (c *Client) projectHint() string {
	if c.QuotaProject != "" {
		return c.QuotaProject
	}
	return "<project>"
}

// ---- API resources (v1alpha) ----------------------------------------------

// APIIssue is the issue resource as returned by the API.
type APIIssue struct {
	ID             string       `json:"id"`
	Title          string       `json:"title"`
	Subtitle       string       `json:"subtitle"`
	ErrorType      string       `json:"errorType"`
	State          string       `json:"state"`
	URI            string       `json:"uri"`
	SampleEvent    string       `json:"sampleEvent"`
	FirstSeenVer   string       `json:"firstSeenVersion"`
	LastSeenVer    string       `json:"lastSeenVersion"`
	CreateTime     string       `json:"createTime"`
	LastUpdateTime string       `json:"lastUpdateTime"`
	Name           string       `json:"name"`
	Variants       []APIVariant `json:"variants"`
}

// APIMetrics holds counts for a report group or interval. The live API sends
// impactedUsersCount; the firebase-tools guide calls it impactedUsers, so both
// are accepted. totalUsersCount/totalSessionsCount are app-wide totals for the
// interval (only populated for SDKs that support crash-free metrics).
type APIMetrics struct {
	StartTime                   string    `json:"startTime"`
	EndTime                     string    `json:"endTime"`
	EventsCount                 flexInt64 `json:"eventsCount"`
	ImpactedUsers               flexInt64 `json:"impactedUsers"`
	ImpactedUsersCount          flexInt64 `json:"impactedUsersCount"`
	SessionsCount               flexInt64 `json:"sessionsCount"`
	ImpactedSessionsCount       flexInt64 `json:"impactedSessionsCount"`
	TotalUsersCount             flexInt64 `json:"totalUsersCount"`
	TotalSessionsCount          flexInt64 `json:"totalSessionsCount"`
	CrashFreeUsersPercentage    float64   `json:"crashFreeUsersPercentage"`
	CrashFreeSessionsPercentage float64   `json:"crashFreeSessionsPercentage"`
}

// Users returns the impacted-user count under either field name.
func (m APIMetrics) Users() int64 {
	if m.ImpactedUsers != 0 {
		return int64(m.ImpactedUsers)
	}
	return int64(m.ImpactedUsersCount)
}

// APIReportGroup is one row of a report.
type APIReportGroup struct {
	Issue   *APIIssue    `json:"issue"`
	Metrics []APIMetrics `json:"metrics"`
}

// APIReport is a report response (e.g. topIssues).
type APIReport struct {
	Name          string           `json:"name"`
	DisplayName   string           `json:"displayName"`
	Groups        []APIReportGroup `json:"groups"`
	NextPageToken string           `json:"nextPageToken"`
}

// APIFrame is a stack frame.
type APIFrame struct {
	Symbol  string    `json:"symbol"`
	File    string    `json:"file"`
	Line    flexInt64 `json:"line"`
	Address flexStr   `json:"address"`
	Offset  flexInt64 `json:"offset"`
	Library string    `json:"library"`
	Owner   string    `json:"owner"`
	Blamed  bool      `json:"blamed"`
}

// APIException is one (possibly nested) exception in an event.
type APIException struct {
	Type             string     `json:"type"`
	Title            string     `json:"title"`
	Subtitle         string     `json:"subtitle"`
	ExceptionMessage string     `json:"exceptionMessage"`
	Nested           bool       `json:"nested"`
	Blamed           bool       `json:"blamed"`
	Frames           []APIFrame `json:"frames"`
}

// APIThread is one thread in an event (native crashes and ANRs).
type APIThread struct {
	Name     string     `json:"name"`
	ThreadID flexStr    `json:"threadId"`
	Crashed  bool       `json:"crashed"`
	Blamed   bool       `json:"blamed"`
	Frames   []APIFrame `json:"frames"`
}

// APIError is a non-exception error record in an event.
type APIError struct {
	Title  string     `json:"title"`
	Blamed bool       `json:"blamed"`
	Frames []APIFrame `json:"frames"`
}

// APIEvent is a single crash event.
type APIEvent struct {
	Name       string         `json:"name"`
	EventTime  string         `json:"eventTime"`
	Issue      *APIIssue      `json:"issue"`
	BlameFrame *APIFrame      `json:"blameFrame"`
	Exceptions []APIException `json:"exceptions"`
	Threads    []APIThread    `json:"threads"`
	Errors     []APIError     `json:"errors"`
}

// APIEvents is the events list response.
type APIEvents struct {
	Events []APIEvent `json:"events"`
}

// APIVariant is an issue variant.
type APIVariant struct {
	ID          string `json:"id"`
	SampleEvent string `json:"sampleEvent"`
	URI         string `json:"uri"`
}

// flexInt64 accepts JSON numbers and numeric strings (int64 is a string in
// Google JSON APIs).
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	var n json.Number = json.Number(s)
	if i, err := n.Int64(); err == nil {
		*f = flexInt64(i)
		return nil
	}
	if fl, err := n.Float64(); err == nil {
		*f = flexInt64(fl)
		return nil
	}
	return nil
}

// flexStr accepts JSON strings or numbers.
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	*f = flexStr(strings.Trim(string(b), `"`))
	if *f == "null" {
		*f = ""
	}
	return nil
}

// Report names accepted by the reports endpoint.
const (
	ReportTopIssues   = "topIssues"
	ReportTopVariants = "topVariants"
)

// Report fetches a named report. The live API rejects filter.issue.id on
// topIssues (HTTP 400); issue-scoped counts must use topVariants, which
// requires it.
func (c *Client) Report(ctx context.Context, appID, report string, f Filter, pageSize int, pageToken string) (APIReport, error) {
	p, err := c.appPath(appID)
	if err != nil {
		return APIReport{}, err
	}
	q := f.values()
	if pageSize > 0 {
		q.Set("page_size", fmt.Sprint(pageSize))
	}
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	var r APIReport
	err = c.get(ctx, p+"/reports/"+report, q, &r)
	return r, err
}

// TopIssuesReport fetches the topIssues report (f.IssueID must be empty).
func (c *Client) TopIssuesReport(ctx context.Context, appID string, f Filter, pageSize int, pageToken string) (APIReport, error) {
	f.IssueID = ""
	return c.Report(ctx, appID, ReportTopIssues, f, pageSize, pageToken)
}

// IssueReport fetches the topVariants report for one issue.
func (c *Client) IssueReport(ctx context.Context, appID string, f Filter, pageSize int, pageToken string) (APIReport, error) {
	return c.Report(ctx, appID, ReportTopVariants, f, pageSize, pageToken)
}

// GetIssue fetches one issue.
func (c *Client) GetIssue(ctx context.Context, appID, issueID string) (APIIssue, error) {
	p, err := c.appPath(appID)
	if err != nil {
		return APIIssue{}, err
	}
	var is APIIssue
	err = c.get(ctx, p+"/issues/"+url.PathEscape(issueID), nil, &is)
	return is, err
}

// ListEvents lists the most recent events matching f.
func (c *Client) ListEvents(ctx context.Context, appID string, f Filter, pageSize int) (APIEvents, error) {
	p, err := c.appPath(appID)
	if err != nil {
		return APIEvents{}, err
	}
	q := f.values()
	if pageSize > 0 {
		q.Set("page_size", fmt.Sprint(pageSize))
	}
	var ev APIEvents
	err = c.get(ctx, p+"/events", q, &ev)
	return ev, err
}

// BatchGetEvents fetches events by resource name (e.g. an issue's sampleEvent).
func (c *Client) BatchGetEvents(ctx context.Context, appID string, names []string) (APIEvents, error) {
	p, err := c.appPath(appID)
	if err != nil {
		return APIEvents{}, err
	}
	q := url.Values{}
	for _, n := range names {
		q.Add("names", n)
	}
	var ev APIEvents
	err = c.get(ctx, p+"/events:batchGet", q, &ev)
	return ev, err
}
