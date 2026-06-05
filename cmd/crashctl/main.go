package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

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
	} else {
		// Human-readable output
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
}

func exitCode(e crashctl.Envelope) int {
	if e.Verdict == "pass" {
		return 0
	}
	if e.Error != nil {
		switch e.Error.Code {
		case "not-found":
			return 3
		case "usage-error":
			return 2
		}
	}
	return 1
}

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
  diag       Check all required tools and credentials
  cheatsheet Print a compact quick-reference`,
	}

	// ---- top ---------------------------------------------------------------
	var (
		topApp   string
		topLimit int
		topJSON  bool
	)
	topCmd := &cobra.Command{
		Use:   "top",
		Short: "Show the top N crash issues for a Firebase app",
		Long: `Fetches the top N crash issues from Firebase Crashlytics for the specified app.

Examples:
  crashctl top --app 1:123456789:android:abcdef
  crashctl top --app <APP_ID> --limit 20 --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if topApp == "" {
				e := crashctl.NewFail("usage-error", "--app is required", "pass --app <FIREBASE_APP_ID>")
				printEnvelope(e, topJSON)
				os.Exit(2)
			}
			result, err := crashctl.FetchTopIssues(topApp, topLimit)
			var env crashctl.Envelope
			if err != nil {
				env = crashctl.NewFail("fetch-error", err.Error(), "ensure firebase CLI is authenticated and the app ID is correct")
			} else {
				env = crashctl.NewOK(result)
			}
			printEnvelope(env, topJSON)
			os.Exit(exitCode(env))
			return nil
		},
	}
	topCmd.Flags().StringVar(&topApp, "app", "", "Firebase App ID (required)")
	topCmd.Flags().IntVar(&topLimit, "limit", 10, "Maximum number of issues to show")
	topCmd.Flags().BoolVar(&topJSON, "json", false, "Output as JSON envelope")

	// ---- issue -------------------------------------------------------------
	var (
		issueApp  string
		issueID   string
		issueJSON bool
	)
	issueCmd := &cobra.Command{
		Use:   "issue",
		Short: "Show full detail and stack trace for a single crash issue",
		Long: `Fetches full detail including stack trace for a single Crashlytics issue.

Examples:
  crashctl issue --issue <ISSUE_ID>
  crashctl issue --app <APP_ID> --issue <ISSUE_ID> --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if issueID == "" {
				e := crashctl.NewFail("usage-error", "--issue is required", "pass --issue <ISSUE_ID>")
				printEnvelope(e, issueJSON)
				os.Exit(2)
			}
			detail, err := crashctl.FetchIssueDetail(issueApp, issueID)
			var env crashctl.Envelope
			if err != nil {
				env = crashctl.NewFail("fetch-error", err.Error(), "ensure firebase CLI is authenticated and the issue ID is correct")
			} else {
				env = crashctl.NewOK(detail)
			}
			printEnvelope(env, issueJSON)
			os.Exit(exitCode(env))
			return nil
		},
	}
	issueCmd.Flags().StringVar(&issueApp, "app", "", "Firebase App ID (optional, helps scope the lookup)")
	issueCmd.Flags().StringVar(&issueID, "issue", "", "Crashlytics issue ID (required)")
	issueCmd.Flags().BoolVar(&issueJSON, "json", false, "Output as JSON envelope")

	// ---- trend -------------------------------------------------------------
	var (
		trendApp   string
		trendIssue string
		trendDays  int
		trendJSON  bool
	)
	trendCmd := &cobra.Command{
		Use:   "trend",
		Short: "Show crash trend over time for an app or issue",
		Long: `Shows crash and affected-user counts by day for the specified window.

Examples:
  crashctl trend --app <APP_ID> --days 7
  crashctl trend --app <APP_ID> --issue <ISSUE_ID> --days 30 --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if trendApp == "" && trendIssue == "" {
				e := crashctl.NewFail("usage-error", "at least --app or --issue is required", "pass --app <FIREBASE_APP_ID> and/or --issue <ISSUE_ID>")
				printEnvelope(e, trendJSON)
				os.Exit(2)
			}
			tr, err := crashctl.FetchTrend(trendApp, trendIssue, trendDays)
			var env crashctl.Envelope
			if err != nil {
				// FetchTrend may return partial data + error (synthetic trend)
				if len(tr.Points) > 0 {
					// Return synthetic data with a warning
					type trendWithWarning struct {
						crashctl.TrendResult
						Warning string `json:"warning"`
					}
					env = crashctl.NewOK(trendWithWarning{TrendResult: tr, Warning: err.Error()})
				} else {
					env = crashctl.NewFail("fetch-error", err.Error(), "ensure firebase CLI is authenticated and the app/issue ID is correct")
				}
			} else {
				env = crashctl.NewOK(tr)
			}
			printEnvelope(env, trendJSON)
			os.Exit(exitCode(env))
			return nil
		},
	}
	trendCmd.Flags().StringVar(&trendApp, "app", "", "Firebase App ID")
	trendCmd.Flags().StringVar(&trendIssue, "issue", "", "Crashlytics issue ID (optional, scopes to one issue)")
	trendCmd.Flags().IntVar(&trendDays, "days", 7, "Number of days to include in trend")
	trendCmd.Flags().BoolVar(&trendJSON, "json", false, "Output as JSON envelope")

	// ---- blame -------------------------------------------------------------
	var (
		blameApp   string
		blameIssue string
		blamePath  string
		blameJSON  bool
	)
	blameCmd := &cobra.Command{
		Use:   "blame",
		Short: "Annotate crash stack frames with git blame",
		Long: `Fetches the stack trace for a crash issue and annotates each frame with
'git blame' output from your local repository.

Examples:
  crashctl blame --issue <ISSUE_ID> --path /path/to/repo
  crashctl blame --app <APP_ID> --issue <ISSUE_ID> --path . --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if blameIssue == "" {
				e := crashctl.NewFail("usage-error", "--issue is required", "pass --issue <ISSUE_ID>")
				printEnvelope(e, blameJSON)
				os.Exit(2)
			}
			if blamePath == "" {
				cwd, err := os.Getwd()
				if err != nil {
					e := crashctl.NewFail("usage-error", "could not determine working directory", "pass --path /path/to/git/repo")
					printEnvelope(e, blameJSON)
					os.Exit(2)
				}
				blamePath = cwd
			}
			result, err := crashctl.RunBlame(blameApp, blameIssue, blamePath)
			var env crashctl.Envelope
			if err != nil {
				env = crashctl.NewFail("blame-error", err.Error(), "ensure firebase CLI is authenticated and --path points to a git repository")
			} else {
				env = crashctl.NewOK(result)
			}
			printEnvelope(env, blameJSON)
			os.Exit(exitCode(env))
			return nil
		},
	}
	blameCmd.Flags().StringVar(&blameApp, "app", "", "Firebase App ID (optional)")
	blameCmd.Flags().StringVar(&blameIssue, "issue", "", "Crashlytics issue ID (required)")
	blameCmd.Flags().StringVar(&blamePath, "path", "", "Path to git repository (defaults to cwd)")
	blameCmd.Flags().BoolVar(&blameJSON, "json", false, "Output as JSON envelope")

	// ---- diag --------------------------------------------------------------
	var diagJSON bool
	diagCmd := &cobra.Command{
		Use:   "diag",
		Short: "Check required tools and credentials",
		Long: `Checks that all tools and environment variables required by crashctl are
available, and reports their status.

Required tools: git, firebase
Required credentials (at least one): FIREBASE_TOKEN, GOOGLE_APPLICATION_CREDENTIALS

Examples:
  crashctl diag
  crashctl diag --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := crashctl.RunDiag()
			var env crashctl.Envelope
			if result.Ready {
				env = crashctl.NewOK(result)
			} else {
				missing := []string{}
				for _, t := range result.Tools {
					if !t.Available {
						missing = append(missing, "tool:"+t.Name)
					}
				}
				authSet := false
				for _, e := range result.EnvVars {
					if e.Set {
						authSet = true
						break
					}
				}
				if !authSet {
					missing = append(missing, "auth:FIREBASE_TOKEN or GOOGLE_APPLICATION_CREDENTIALS")
				}
				env = crashctl.NewFail(
					"diag-fail",
					"not ready: missing "+strings.Join(missing, ", "),
					"install missing tools and set required environment variables",
				)
				// Still include the diag result in the error for introspection
				if !diagJSON {
					b, _ := json.MarshalIndent(result, "", "  ")
					fmt.Println(string(b))
				} else {
					// Include result alongside error in a combined output
					type diagFail struct {
						crashctl.DiagResult
					}
					b, _ := crashctl.MarshalPretty(crashctl.Envelope{
						SchemaVersion: "1",
						Verdict:       "fail",
						Result:        result,
						Error:         env.Error,
					})
					fmt.Println(string(b))
					os.Exit(1)
				}
			}
			printEnvelope(env, diagJSON)
			os.Exit(exitCode(env))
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

	rootCmd.AddCommand(topCmd, issueCmd, trendCmd, blameCmd, diagCmd, cheatsheetCmd)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(2)
	}
}

const cheatsheetText = `
╔══════════════════════════════════════════════════════════════════════════╗
║                        crashctl  cheatsheet                             ║
╠══════════════════════════════════════════════════════════════════════════╣
║  SETUP                                                                  ║
║  export FIREBASE_TOKEN=$(firebase login:ci)                             ║
║  # OR: export GOOGLE_APPLICATION_CREDENTIALS=/path/service-account.json ║
╠══════════════════════════════════════════════════════════════════════════╣
║  DIAGNOSTICS                                                            ║
║  crashctl diag                          # check tools + credentials     ║
║  crashctl diag --json                   # JSON envelope output          ║
╠══════════════════════════════════════════════════════════════════════════╣
║  TOP CRASHES                                                            ║
║  crashctl top --app <APP_ID>            # top 10 issues                 ║
║  crashctl top --app <APP_ID> --limit 20 # top 20 issues                 ║
║  crashctl top --app <APP_ID> --json     # JSON envelope                 ║
╠══════════════════════════════════════════════════════════════════════════╣
║  ISSUE DETAIL                                                           ║
║  crashctl issue --issue <ISSUE_ID>      # full detail + stack           ║
║  crashctl issue --app <APP_ID> \        #   (app scopes the lookup)     ║
║               --issue <ISSUE_ID>                                        ║
╠══════════════════════════════════════════════════════════════════════════╣
║  TREND                                                                  ║
║  crashctl trend --app <APP_ID>          # 7-day app trend               ║
║  crashctl trend --app <APP_ID> \                                        ║
║               --issue <ID> --days 30   # 30-day issue trend             ║
╠══════════════════════════════════════════════════════════════════════════╣
║  BLAME                                                                  ║
║  crashctl blame --issue <ISSUE_ID>      # git blame from cwd            ║
║  crashctl blame --issue <ID> \                                          ║
║               --path /repo             # blame from specific repo       ║
╠══════════════════════════════════════════════════════════════════════════╣
║  GLOBAL FLAGS                                                           ║
║  --json    Structured JSON output:                                      ║
║            {"schema_version":"1","verdict":"pass/fail","result":{...}} ║
╠══════════════════════════════════════════════════════════════════════════╣
║  EXIT CODES                                                             ║
║  0 = success   1 = failure   2 = usage error   3 = not found           ║
╠══════════════════════════════════════════════════════════════════════════╣
║  PIPELINE INTEGRATION  (crash_triage)                                  ║
║  crashctl top --app $APP --json | jq '.result.issues[0].issue_id'      ║
║  ISSUE=$(crashctl top --app $APP --json | jq -r \                      ║
║           '.result.issues[0].issue_id')                                ║
║  crashctl blame --issue $ISSUE --path . --json                         ║
╚══════════════════════════════════════════════════════════════════════════╝
`
