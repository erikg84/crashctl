package crashctl

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAPIErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       map[string]any
		principal  string
		wantCode   string
		wantSubstr string
	}{
		{
			name: "service disabled", status: 403,
			body: map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED",
				"message": "Firebase Crashlytics API has not been used in project demo-proj before or it is disabled.",
				"details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "SERVICE_DISABLED",
					"metadata": map[string]any{"consumer": "projects/demo-proj", "service": "firebasecrashlytics.googleapis.com"}}}}},
			wantCode: CodeHumanActionRequired, wantSubstr: "gcloud services enable firebasecrashlytics.googleapis.com --project demo-proj",
		},
		{
			name: "permission denied names the SA", status: 403, principal: "sa@demo.iam.gserviceaccount.com",
			body:     map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED", "message": "The caller does not have permission"}},
			wantCode: CodeHumanActionRequired, wantSubstr: "gcloud projects add-iam-policy-binding proj-a --member=serviceAccount:sa@demo.iam.gserviceaccount.com --role=roles/firebasecrashlytics.viewer",
		},
		{
			name: "not found", status: 404,
			body:     map[string]any{"error": map[string]any{"code": 404, "status": "NOT_FOUND", "message": "nope"}},
			wantCode: CodeNotFound,
		},
		{
			name: "unauthenticated", status: 401,
			body:     map[string]any{"error": map[string]any{"code": 401, "status": "UNAUTHENTICATED", "message": "bad token"}},
			wantCode: CodeAuthFailed,
		},
		{
			name: "bad request", status: 400,
			body:     map[string]any{"error": map[string]any{"code": 400, "status": "INVALID_ARGUMENT", "message": "Request contains an invalid argument."}},
			wantCode: CodeAPIError, wantSubstr: "90 days",
		},
		{
			name: "server error", status: 503,
			body:     map[string]any{"error": map[string]any{"code": 503, "status": "UNAVAILABLE", "message": "try later"}},
			wantCode: CodeAPIError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, tc.status, tc.body) })
			c := api.client("service_account")
			c.Creds.Principal = tc.principal
			_, err := c.GetIssue(context.Background(), testAppID, "x")
			ce := AsCoded(err, "", "")
			if ce.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q (%v)", ce.Code, tc.wantCode, err)
			}
			if tc.wantSubstr != "" && !strings.Contains(ce.Suggestion, tc.wantSubstr) {
				t.Errorf("suggestion %q lacks %q", ce.Suggestion, tc.wantSubstr)
			}
		})
	}
}

func TestProjectNumberAndAppIDParsing(t *testing.T) {
	if n, err := ProjectNumberFromAppID("1:983:android:a1"); err != nil || n != "983" {
		t.Errorf("got %q %v", n, err)
	}
	if _, err := ProjectNumberFromAppID("org.example.app"); AsCoded(err, "", "").Code != CodeUsage {
		t.Errorf("err = %v", err)
	}
	for s, want := range map[string]bool{"1:983:android:a1": true, "1:983:ios:a1": true, "org.example": false, "1:2:3": false, "overheadview": false} {
		if IsFirebaseAppID(s) != want {
			t.Errorf("IsFirebaseAppID(%q) != %v", s, want)
		}
	}
}

func TestFlexDecoding(t *testing.T) {
	var m APIMetrics
	if err := jsonUnmarshal(`{"eventsCount":"56","impactedUsers":3,"impactedUsersCount":"4"}`, &m); err != nil {
		t.Fatal(err)
	}
	if m.EventsCount != 56 || m.Users() != 3 {
		t.Errorf("m = %+v users=%d", m, m.Users())
	}
	var m2 APIMetrics
	_ = jsonUnmarshal(`{"impactedUsersCount":"4"}`, &m2)
	if m2.Users() != 4 {
		t.Errorf("users = %d", m2.Users())
	}
}

func TestParseErrorTypes(t *testing.T) {
	got, err := ParseErrorTypes("fatal, ANR,non-fatal")
	if err != nil || strings.Join(got, ",") != "FATAL,ANR,NON_FATAL" {
		t.Errorf("got %v %v", got, err)
	}
	if got, _ := ParseErrorTypes("all"); got != nil {
		t.Errorf("all -> %v", got)
	}
	if _, err := ParseErrorTypes("bogus"); AsCoded(err, "", "").Code != CodeUsage {
		t.Errorf("err = %v", err)
	}
}

func TestEnvelopeHelpers(t *testing.T) {
	b, err := MarshalPretty(NewFail(CodeHumanActionRequired, "m", "run `x <y>` & z"))
	if err != nil || !strings.Contains(string(b), "`x <y>` & z") {
		t.Errorf("MarshalPretty must not HTML-escape: %s", b)
	}
	if !strings.Contains(string(b), `"schema_version": "1"`) {
		t.Errorf("missing schema_version: %s", b)
	}
	for code, want := range map[string]int{CodeUsage: 2, CodeNotFound: 3, CodeUnknownApp: 3, CodeMissingCredentials: 1, CodeHumanActionRequired: 1} {
		if got := ExitCodeFor(NewFail(code, "", "")); got != want {
			t.Errorf("ExitCodeFor(%s) = %d, want %d", code, got, want)
		}
	}
	if ExitCodeFor(NewOK(1)) != 0 {
		t.Error("pass must exit 0")
	}
}
