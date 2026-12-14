package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	crashctl "github.com/dallaslabs/crashctl/pkg"
	"github.com/spf13/cobra"
)

// ---- helpers ---------------------------------------------------------------

func printEnvelope(e crashctl.Envelope, asJSON bool) {
	if asJSON {
		b, err := crashctl.MarshalPretty(e)
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(b))
		return
	}
	if e.Verdict == "pass" {
		b, _ := json.MarshalIndent(e.Result, "", "  ")
		fmt.Println(string(b))
	} else if e.Error != nil {
		fmt.Fprintf(os.Stderr, "Error [%s]: %s\n", e.Error.Code, e.Error.Message)
		if e.Error.Suggestion != "" {
			fmt.Fprintf(os.Stderr, "Suggestion: %s\n", e.Error.Suggestion)
		}
	}
}

// finish prints the envelope and exits with the documented code.
func finish(e crashctl.Envelope, asJSON bool) {
	printEnvelope(e, asJSON)
	os.Exit(crashctl.ExitCodeFor(e))
}

// appFlags are the per-app selection flags shared by the data commands.
type appFlags struct {
	app      string
	project  string
	platform string
}

func (a *appFlags) register(cmd *cobra.Command, appHelp string) {
	cmd.Flags().StringVar(&a.app, "app", "", appHelp)
	cmd.Flags().StringVar(&a.project, "project", "", "Firebase/GCP project ID (overrides the registry's firebase_project and FIREBASE_PROJECT_ID)")
	cmd.Flags().StringVar(&a.platform, "platform", "", "android|ios: which Firebase app of an alias to use (default android, else ios)")
}

func envProject() string {
	if v := os.Getenv("FIREBASE_PROJECT_ID"); v != "" {
		return v
	}
	return os.Getenv("FIREBASE_PROJECT")
}

// setup resolves the app, finds credentials and builds the service.
func setup(a appFlags) (*crashctl.Service, crashctl.Target, error) {
	reg, err := crashctl.LoadRegistry(crashctl.AppsFilePath(os.Getenv))
	if err != nil {
		return nil, crashctl.Target{}, err
	}
	t, err := reg.Resolve(crashctl.ResolveOptions{App: a.app, Platform: a.platform, Project: a.project, EnvProj: envProject()})
	if err != nil {
		return nil, crashctl.Target{}, err
	}
	creds, err := crashctl.FindCredentials(os.Getenv, nil)
	if err != nil {
		return nil, t, err
	}
	return &crashctl.Service{Client: crashctl.NewClient(creds, t.QuotaProject())}, t, nil
}

func newCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Minute)
}

const appHelpRequired = "Firebase App ID (1:<num>:android:<id>), registry alias, or package name (required)"

const dataSourceHelp = `
Data source: the Crashlytics REST API (firebasecrashlytics.googleapis.com/v1alpha,
the surface firebase-tools uses for its Crashlytics tools). Read-only.
Credentials: GOOGLE_APPLICATION_CREDENTIALS, then PLAY_KEY_FILE (service-account
JSON), then gcloud application-default credentials. The principal needs the
Firebase Crashlytics Viewer role and the project needs
firebasecrashlytics.googleapis.com enabled.
Aliases come from $FIREBASE_APPS_FILE (default ~/.config/dallaslabs/firebase-apps.json;
on Windows %USERPROFILE%\.config\dallaslabs\firebase-apps.json).`

// ---- root ------------------------------------------------------------------

func main() {
	rootCmd := &cobra.Command{
		Use:   "crashctl",
		Short: "Crash analysis — Firebase Crashlytics, top issues, stack traces, git blame",
		Long: `crashctl is a CLI for Firebase Crashlytics crash analysis.

Commands:
  top        Show the top N crash issues for an app
  issue      Show full detail + stack trace for a single issue
  trend      Show crash trend over time
  blame      Annotate stack frames with git blame
  apps       List the app registry (aliases -> Firebase apps)
  diag       Check all required tools and credentials
  cheatsheet Print a compact quick-reference
` + dataSourceHelp,
	}

	// ---- top ---------------------------------------------------------------
	var (
		topApp   appFlags
		topLimit int
		topDays  int
		topType  string
		topJSON  bool
	)
	topCmd := &cobra.Command{
		Use:   "top",
		Short: "Show the top N crash issues for a Firebase app",
		Long: `Fetches the top N Crashlytics issues (by event count) for the app over the last --days.

Examples:
  crashctl top --app 1:123456789:android:abcdef
  crashctl top --app overheadview --days 30 --type fatal --json
  crashctl top --app overheadview --platform ios --limit 20
` + dataSourceHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			types, err := crashctl.ParseErrorTypes(topType)
			if err == nil {
				err = crashctl.ValidateDays(topDays)
			}
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeUsage, ""), topJSON)
			}
			svc, t, err := setup(topApp)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), topJSON)
			}
			ctx, cancel := newCtx()
			defer cancel()
			result, err := svc.FetchTopIssues(ctx, t, topLimit, topDays, types)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), topJSON)
			}
			finish(crashctl.NewOK(result), topJSON)
			return nil
		},
	}
	topApp.register(topCmd, appHelpRequired)
	topCmd.Flags().IntVar(&topLimit, "limit", 10, "Maximum number of issues to show")
	topCmd.Flags().IntVar(&topDays, "days", 7, "Look-back window in days (1-90)")
	topCmd.Flags().StringVar(&topType, "type", "all", "Error types: all, fatal, non_fatal, anr (comma separated)")
	topCmd.Flags().BoolVar(&topJSON, "json", false, "Output as JSON envelope")

	// ---- issue -------------------------------------------------------------
	var (
		issueApp  appFlags
		issueID   string
		issueDays int
		issueJSON bool
	)
	issueCmd := &cobra.Command{
		Use:   "issue",
		Short: "Show full detail and stack trace for a single crash issue",
		Long: `Fetches issue metadata, event/user counts over --days and the stack trace of
the most recent event.

Examples:
  crashctl issue --app <APP_ID|alias> --issue <ISSUE_ID>
  crashctl issue --app overheadview --issue <ISSUE_ID> --days 30 --json
` + dataSourceHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			if issueID == "" {
				finish(crashctl.NewFail(crashctl.CodeUsage, "--issue is required", "pass --issue <ISSUE_ID>"), issueJSON)
			}
			if err := crashctl.ValidateDays(issueDays); err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeUsage, ""), issueJSON)
			}
			svc, t, err := setup(issueApp)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), issueJSON)
			}
			ctx, cancel := newCtx()
			defer cancel()
			detail, err := svc.FetchIssueDetail(ctx, t, issueID, issueDays)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), issueJSON)
			}
			finish(crashctl.NewOK(detail), issueJSON)
			return nil
		},
	}
	issueApp.register(issueCmd, appHelpRequired)
	issueCmd.Flags().StringVar(&issueID, "issue", "", "Crashlytics issue ID (required)")
	issueCmd.Flags().IntVar(&issueDays, "days", 7, "Window for event/user counts in days (1-90)")
	issueCmd.Flags().BoolVar(&issueJSON, "json", false, "Output as JSON envelope")

	// ---- trend -------------------------------------------------------------
	var (
		trendApp   appFlags
		trendIssue string
		trendDays  int
		trendType  string
		trendJSON  bool
	)
	trendCmd := &cobra.Command{
		Use:   "trend",
		Short: "Show crash trend over time for an app or issue",
		Long: `Shows event and impacted-user counts per UTC day for the last --days
(one API query per day).

Examples:
  crashctl trend --app <APP_ID|alias> --days 7
  crashctl trend --app overheadview --issue <ISSUE_ID> --days 30 --json
` + dataSourceHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			types, err := crashctl.ParseErrorTypes(trendType)
			if err == nil {
				err = crashctl.ValidateDays(trendDays)
			}
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeUsage, ""), trendJSON)
			}
			svc, t, err := setup(trendApp)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), trendJSON)
			}
			ctx, cancel := newCtx()
			defer cancel()
			tr, err := svc.FetchTrend(ctx, t, trendIssue, trendDays, types)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), trendJSON)
			}
			finish(crashctl.NewOK(tr), trendJSON)
			return nil
		},
	}
	trendApp.register(trendCmd, appHelpRequired)
	trendCmd.Flags().StringVar(&trendIssue, "issue", "", "Crashlytics issue ID (optional, scopes to one issue)")
	trendCmd.Flags().IntVar(&trendDays, "days", 7, "Number of days to include in trend (1-90)")
	trendCmd.Flags().StringVar(&trendType, "type", "all", "Error types: all, fatal, non_fatal, anr (comma separated)")
	trendCmd.Flags().BoolVar(&trendJSON, "json", false, "Output as JSON envelope")

	// ---- blame -------------------------------------------------------------
	var (
		blameApp   appFlags
		blameIssue string
		blamePath  string
		blameJSON  bool
	)
	blameCmd := &cobra.Command{
		Use:   "blame",
		Short: "Annotate crash stack frames with git blame",
		Long: `Fetches the stack trace of the issue's most recent event and annotates each
frame with 'git blame' output from your local repository (bare Crashlytics
file names are located with git ls-files).

Examples:
  crashctl blame --app <APP_ID|alias> --issue <ISSUE_ID> --path /path/to/repo
  crashctl blame --app overheadview --issue <ISSUE_ID> --path . --json
` + dataSourceHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			if blameIssue == "" {
				finish(crashctl.NewFail(crashctl.CodeUsage, "--issue is required", "pass --issue <ISSUE_ID>"), blameJSON)
			}
			if blamePath == "" {
				cwd, err := os.Getwd()
				if err != nil {
					finish(crashctl.NewFail(crashctl.CodeUsage, "could not determine working directory", "pass --path /path/to/git/repo"), blameJSON)
				}
				blamePath = cwd
			}
			svc, t, err := setup(blameApp)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), blameJSON)
			}
			ctx, cancel := newCtx()
			defer cancel()
			result, err := svc.RunBlame(ctx, t, blameIssue, blamePath)
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeAPIError, ""), blameJSON)
			}
			finish(crashctl.NewOK(result), blameJSON)
			return nil
		},
	}
	blameApp.register(blameCmd, appHelpRequired)
	blameCmd.Flags().StringVar(&blameIssue, "issue", "", "Crashlytics issue ID (required)")
	blameCmd.Flags().StringVar(&blamePath, "path", "", "Path to git repository (defaults to cwd)")
	blameCmd.Flags().BoolVar(&blameJSON, "json", false, "Output as JSON envelope")

	// ---- apps --------------------------------------------------------------
	var appsJSON bool
	appsCmd := &cobra.Command{
		Use:   "apps",
		Short: "List the app registry (aliases -> Firebase apps)",
		Long: `Prints the app registry read from $FIREBASE_APPS_FILE (default
~/.config/dallaslabs/firebase-apps.json; on Windows
%USERPROFILE%\.config\dallaslabs\firebase-apps.json). Format:

  {"apps": {"overheadview": {
      "firebase_project": "overhead-499219",
      "android_package": "org.dallaslabs.overhead",
      "firebase_app_id_android": "1:<num>:android:<id>",
      "ios_bundle_id": "...", "firebase_app_id_ios": "1:<num>:ios:<id>"}}}

firebase_project matches appctl's per-app firebase_project field.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, err := crashctl.LoadRegistry(crashctl.AppsFilePath(os.Getenv))
			if err != nil {
				finish(crashctl.FailFromError(err, crashctl.CodeUsage, ""), appsJSON)
			}
			finish(crashctl.NewOK(reg), appsJSON)
			return nil
		},
	}
	appsCmd.Flags().BoolVar(&appsJSON, "json", false, "Output as JSON envelope")

	// ---- diag --------------------------------------------------------------
	var diagJSON bool
	diagCmd := &cobra.Command{
		Use:   "diag",
		Short: "Check required tools and credentials",
		Long: `Checks git, Google credentials and the app registry (no network calls).

Required: git; credentials from GOOGLE_APPLICATION_CREDENTIALS, PLAY_KEY_FILE or
gcloud application-default credentials. The firebase CLI is reported but not
used (code UNSUPPORTED_FIREBASE_CLI: firebase-tools has no crashlytics:issues:*).

Examples:
  crashctl diag
  crashctl diag --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := crashctl.RunDiag()
			if result.Ready {
				finish(crashctl.NewOK(result), diagJSON)
			}
			var missing []string
			code, suggestion := "diag-fail", "install git and configure credentials"
			for _, t := range result.Tools {
				if t.Required && !t.Available {
					missing = append(missing, "tool:"+t.Name)
				}
			}
			if result.CredError != nil {
				missing = append(missing, "credentials")
				code, suggestion = result.CredError.Code, result.CredError.Suggestion
			}
			if len(missing) == 0 {
				missing = append(missing, "app registry "+result.AppsFile+" is invalid")
			}
			env := crashctl.Envelope{SchemaVersion: "1", Verdict: "fail", Result: result,
				Error: &crashctl.AppError{Code: code, Message: "not ready: missing " + strings.Join(missing, ", "), Suggestion: suggestion}}
			if !diagJSON {
				b, _ := json.MarshalIndent(result, "", "  ")
				fmt.Println(string(b))
			}
			finish(env, diagJSON)
			return nil
		},
	}
	diagCmd.Flags().BoolVar(&diagJSON, "json", false, "Output as JSON envelope")

	// ---- cheatsheet --------------------------------------------------------
	cheatsheetCmd := &cobra.Command{
		Use:   "cheatsheet",
		Short: "Print a compact quick-reference for crashctl",
		Long:  "Prints a quick-reference card for all crashctl commands and flags.",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Print(cheatsheetText)
			return nil
		},
	}

	rootCmd.AddCommand(topCmd, issueCmd, trendCmd, blameCmd, appsCmd, diagCmd, cheatsheetCmd)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(2)
	}
}

const cheatsheetText = `
crashctl cheatsheet
===================

SETUP (any one; read-only Crashlytics REST API, no firebase CLI)
  export GOOGLE_APPLICATION_CREDENTIALS=/path/sa.json   # Crashlytics Viewer role
  export PLAY_KEY_FILE=/path/sa.json                    # appctl's name, same SA
  gcloud auth application-default login                 # user ADC fallback
  export FIREBASE_APPS_FILE=~/.config/dallaslabs/firebase-apps.json  # aliases

DIAGNOSTICS
  crashctl diag [--json]                 tools, credentials, registry
  crashctl apps [--json]                 registered aliases

TOP CRASHES  (--app: Firebase App ID, alias or package)
  crashctl top --app <APP>               top 10, last 7 days, all types
  crashctl top --app <APP> --days 30 --type fatal --limit 20 --json
  crashctl top --app <alias> --platform ios --project <gcp-project>

ISSUE DETAIL
  crashctl issue --app <APP> --issue <ISSUE_ID> [--days 30] [--json]

TREND  (one query per UTC day, 1-90 days)
  crashctl trend --app <APP> --days 14
  crashctl trend --app <APP> --issue <ID> --days 30 --type fatal

BLAME
  crashctl blame --app <APP> --issue <ID> --path /repo [--json]

JSON ENVELOPE
  {"schema_version":"1","verdict":"pass","result":{...}}
  {"schema_version":"1","verdict":"fail","error":{"code","message","suggestion"}}

ERROR CODES
  usage-error (exit 2)  not-found / UNKNOWN_APP (exit 3)
  MISSING_CREDENTIALS  AUTH_FAILED  CRASHLYTICS_API_ERROR
  HUMAN_ACTION_REQUIRED  (grant roles/firebasecrashlytics.viewer or enable
                          firebasecrashlytics.googleapis.com; see suggestion)
  UNSUPPORTED_FIREBASE_CLI (diag only: firebase-tools lacks crashlytics:issues:*)

EXIT CODES  0 success  1 failure  2 usage  3 not found

PIPELINE
  ISSUE=$(crashctl top --app $APP --json | jq -r '.result.issues[0].issue_id')
  crashctl blame --app $APP --issue $ISSUE --path . --json
`
