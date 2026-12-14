package crashctl

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchTopIssues(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1alpha/projects/111/apps/"+testAppID+"/reports/topIssues" {
			t.Errorf("path = %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("page_size") != "2" || q.Get("filter.interval.start_time") != "2026-11-14T12:00:00Z" || q.Get("filter.interval.end_time") != "2026-12-14T12:00:00Z" {
			t.Errorf("query = %v", q)
		}
		if got := q["filter.issue.error_types"]; len(got) != 1 || got[0] != "FATAL" {
			t.Errorf("error types = %v", got)
		}
		if q.Get("filter.issue.id") != "" {
			t.Errorf("topIssues must not send filter.issue.id (API rejects it)")
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("auth header = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("x-goog-user-project") != "" {
			t.Errorf("service-account calls must not send x-goog-user-project")
		}
		writeJSON(w, 200, map[string]any{"groups": []any{
			reportGroup("i1", "FATAL", "56", "4"), reportGroup("i2", "FATAL", "3", "1"), reportGroup("i3", "FATAL", "1", "1"),
		}})
	})
	svc := &Service{Client: api.client("service_account"), Now: fixedNow}
	res, err := svc.FetchTopIssues(context.Background(), Target{AppID: testAppID, Alias: "demo", ProjectID: "proj-a"}, 2, 30, []string{"FATAL"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 2 || res.Issues[0].IssueID != "i1" || res.Issues[0].EventCount != 56 || res.Issues[0].UserCount != 4 {
		t.Fatalf("issues = %+v", res.Issues)
	}
	if res.Issues[0].ErrorType != "FATAL" || res.Issues[0].State != "OPEN" || res.Issues[0].LastSeen != "1.2" {
		t.Errorf("issue fields = %+v", res.Issues[0])
	}
	if res.TotalUsers != 22 || res.TotalSessions != 61 || res.Source != DataSource || res.Alias != "demo" || res.Days != 30 {
		t.Errorf("result = %+v", res)
	}
}

func TestUserCredentialsSendQuotaProject(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-user-project") != "proj-a" {
			t.Errorf("x-goog-user-project = %q", r.Header.Get("x-goog-user-project"))
		}
		writeJSON(w, 200, map[string]any{})
	})
	svc := &Service{Client: api.client("authorized_user"), Now: fixedNow}
	res, err := svc.FetchTopIssues(context.Background(), Target{AppID: testAppID}, 10, 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Issues == nil || len(res.Issues) != 0 {
		t.Errorf("empty report must yield an empty (non-nil) list, got %#v", res.Issues)
	}
}

func TestFetchIssueDetail(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		base := "/v1alpha/projects/111/apps/" + testAppID
		switch r.URL.Path {
		case base + "/issues/i1":
			if len(r.URL.Query()) != 0 {
				t.Errorf("issues.get must not send filters (API rejects them): %v", r.URL.Query())
			}
			writeJSON(w, 200, reportGroup("i1", "FATAL", "0", "0")["issue"])
		case base + "/reports/topVariants":
			if r.URL.Query().Get("filter.issue.id") != "i1" {
				t.Errorf("topVariants needs the issue filter")
			}
			writeJSON(w, 200, map[string]any{"groups": []any{variantGroup("3", "2"), variantGroup("1", "1")}})
		case base + "/events":
			if r.URL.Query().Get("filter.issue.id") != "i1" || r.URL.Query().Get("filter.interval.start_time") == "" {
				t.Errorf("events query = %v", r.URL.Query())
			}
			writeJSON(w, 200, map[string]any{"events": []any{sampleEvent()}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(500)
		}
	})
	svc := &Service{Client: api.client("service_account"), Now: fixedNow}
	d, err := svc.FetchIssueDetail(context.Background(), Target{AppID: testAppID}, "i1", 30)
	if err != nil {
		t.Fatal(err)
	}
	if d.EventCount != 4 || d.UserCount != 3 {
		t.Errorf("counts = %d/%d, want 4/3 (summed over variants)", d.EventCount, d.UserCount)
	}
	if len(d.Stack) != 2 || d.Stack[1].File != "Foo.kt" || d.Stack[1].Line != 74 || !d.Stack[1].Blamed || d.Stack[1].Owner != "DEVELOPER" {
		t.Errorf("stack = %+v", d.Stack)
	}
	if d.Exception != "java.lang.IllegalStateException: boom" || d.BlameFrame == nil || d.BlameFrame.Line != 74 {
		t.Errorf("exception/blame = %q %+v", d.Exception, d.BlameFrame)
	}
}

func TestFetchIssueDetailFallsBackToSampleEvent(t *testing.T) {
	var batchCalled bool
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		base := "/v1alpha/projects/111/apps/" + testAppID
		switch r.URL.Path {
		case base + "/issues/i1":
			writeJSON(w, 200, reportGroup("i1", "FATAL", "0", "0")["issue"])
		case base + "/reports/topVariants":
			writeJSON(w, 200, map[string]any{})
		case base + "/events":
			writeJSON(w, 200, map[string]any{})
		case base + "/events:batchGet":
			batchCalled = true
			if r.URL.Query().Get("names") != "projects/111/apps/"+testAppID+"/events/E1" {
				t.Errorf("names = %v", r.URL.Query())
			}
			writeJSON(w, 200, map[string]any{"events": []any{sampleEvent()}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	svc := &Service{Client: api.client("service_account"), Now: fixedNow}
	d, err := svc.FetchIssueDetail(context.Background(), Target{AppID: testAppID}, "i1", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !batchCalled || len(d.Stack) != 2 || d.EventCount != 0 {
		t.Fatalf("batch=%v detail=%+v", batchCalled, d)
	}
}

func TestFetchIssueDetailRequiresIssue(t *testing.T) {
	svc := &Service{Client: &Client{}, Now: fixedNow}
	_, err := svc.FetchIssueDetail(context.Background(), Target{AppID: testAppID}, " ", 7)
	if AsCoded(err, "", "").Code != CodeUsage {
		t.Fatalf("err = %v", err)
	}
}

func TestFetchTrendPerDay(t *testing.T) {
	var starts []string
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		starts = append(starts, q.Get("filter.interval.start_time")+"|"+q.Get("filter.interval.end_time"))
		if strings.HasSuffix(r.URL.Path, "/reports/topIssues") {
			if q.Get("page_token") == "" {
				writeJSON(w, 200, map[string]any{"groups": []any{reportGroup("i1", "FATAL", "2", "1")}, "nextPageToken": "p2"})
				return
			}
			writeJSON(w, 200, map[string]any{"groups": []any{reportGroup("i2", "FATAL", "1", "1")}})
			return
		}
		t.Errorf("unexpected path %s", r.URL.Path)
	})
	svc := &Service{Client: api.client("service_account"), Now: fixedNow}
	tr, err := svc.FetchTrend(context.Background(), Target{AppID: testAppID}, "", 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Points) != 3 {
		t.Fatalf("points = %+v", tr.Points)
	}
	want := []string{"2026-12-12", "2026-12-13", "2026-12-14"}
	for i, p := range tr.Points {
		if p.Date != want[i] || p.Crashes != 3 || p.Users != 2 {
			t.Errorf("point %d = %+v", i, p)
		}
	}
	if starts[0] != "2026-12-12T00:00:00Z|2026-12-13T00:00:00Z" {
		t.Errorf("first window = %s", starts[0])
	}
	if last := starts[len(starts)-1]; last != "2026-12-14T00:00:00Z|2026-12-14T12:00:00Z" {
		t.Errorf("last window must end at now: %s", last)
	}
}

func TestFetchTrendIssueUsesTopVariants(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/reports/topVariants") || r.URL.Query().Get("filter.issue.id") != "i1" {
			t.Errorf("issue trend request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		writeJSON(w, 200, map[string]any{"groups": []any{variantGroup("5", "2")}})
	})
	svc := &Service{Client: api.client("service_account"), Now: fixedNow}
	tr, err := svc.FetchTrend(context.Background(), Target{AppID: testAppID}, "i1", 2, []string{"FATAL"})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Points[0].Crashes != 5 || tr.IssueID != "i1" {
		t.Fatalf("trend = %+v", tr)
	}
}

func TestDaysValidation(t *testing.T) {
	svc := &Service{Client: &Client{}, Now: fixedNow}
	for _, d := range []int{0, 91, -1} {
		if _, err := svc.FetchTrend(context.Background(), Target{AppID: testAppID}, "", d, nil); AsCoded(err, "", "").Code != CodeUsage {
			t.Errorf("days=%d err=%v", d, err)
		}
		if _, err := svc.FetchTopIssues(context.Background(), Target{AppID: testAppID}, 5, d, nil); AsCoded(err, "", "").Code != CodeUsage {
			t.Errorf("top days=%d err=%v", d, err)
		}
	}
}

func TestBlameFramesWithGitRepo(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(git, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, "app", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "src", "Foo.kt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "add foo")
	frames := BlameFrames(dir, []FirebaseStackFrame{{File: "Foo.kt", Line: 2}, {Symbol: "nofile"}})
	if frames[0].Blame != "Tester: add foo" {
		t.Errorf("blame = %q", frames[0].Blame)
	}
	if frames[1].Blame != "" {
		t.Errorf("frame without file should not be blamed: %q", frames[1].Blame)
	}
}

func TestParseBlameOutput(t *testing.T) {
	if got := parseBlameOutput("abc 1 1 1\nauthor Jane\nsummary fix it\n"); got != "Jane: fix it" {
		t.Errorf("got %q", got)
	}
	if got := parseBlameOutput(""); got != "no blame info" {
		t.Errorf("got %q", got)
	}
}
