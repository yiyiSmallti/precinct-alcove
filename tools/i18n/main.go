// Command i18n extracts Simplified Chinese UI copy and checks embedded catalogs.
// Run from the repository root: go run ./tools/i18n extract (or check).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const dir = "internal/i18n/locales"

type catalog map[string]string

// These tables and stable identifiers are translated at their point of
// display. Keep comparisons, persisted choices and protocol values unchanged.
var tables = map[string]string{
	"shell/command_feedback.go":       "noMatches missingPath recoveredCommand",
	"shell/legacy.go":                 "legacyDSHPreparingTitle legacyDSHPreparingNote legacyDSHGoneNote",
	"shell/effort.go":                 "effortStyles",
	"shell/prworkbench.go":            "prActionNames prMethods",
	"shell/models_view.go":            "providerGroups effortNames",
	"core/credentials/credentials.go": "Providers Protocols",
	"core/credentials/zcode.go":       "ZCodeLogins",
	"mesh/signal_client.go":           "PunchConsentText",
	"shell/settings_project.go":       "projectIcons projectColors",
	"app/settings_project.go":         "CheckCommitAuthor",
	"shell/settings.go":               "settingsNavGroups zooms sysMono",
	"shell/theme.go":                  "institutions",
	"shell/wskind.go":                 "wsKinds addOrgFolder",
	"shell/shell.go":                  "scratchName",
	"shell/sidebar.go":                "toBoard",
	"shell/board_filter.go":           "prFilters",
	"shell/layers.go":                 "layerKinds",
	"shell/bot_memory.go":             "botMemoryChoices",
	"shell/work_modes.go":             "workGoal workLoop workPlan",
	"shell/task_overview.go":          "noGitRepo",
	"shell/conversation.go":           "followUp waitFollowUp stopFollowUp keyFollowUp retryFollowUp foldWords toolVerb",
	"core/permission/permission.go":   "Hints Labels",
	"plugins/sidecar/api.go":          "PanelTaskStates",
	"app/alerts.go":                   "taskTransition",
	"shell/contacts.go":               "tipExecutor tipDelegates",
	"shell/diffview.go":               "diffStatusLabels",
	"shell/language.go":               "terminalStartup",
	"shell/appearance.go":             "sysUIFont sysChatFont sysEditorFont followAppTheme",
	"core/theme/builtin.go":           "builtinSpecs",
	"shell/shortcuts.go":              "windowShortcuts",
	"shell/shortcuts_view.go":         "shortcutFilters",
	"shell/terminals.go":              "remoteTerminalErr codexWaits agyWaits",
	"shell/plugins.go":                "knownPluginNames",
	"shell/artifacts_view.go":         "artifactKinds artifactTargets",
	"shell/projectsecrets_view.go":    "projectSecretProviders",
	"shell/onboarding_view.go":        "onboardingStepTitles onboardingProviders",
	"shell/uninstall_view.go":         "uninstallCategories",
	"app/guidance.go":                 "EvaluateSetupGuide ContextualTips",
	"shell/mail_view.go":              "mailWords",
}

// promptTables hold {label, prompt} rows: only the label is UI copy.
var promptTables = map[string]string{"shell/visual_reply.go": "visualPrompts"}

func literal(e ast.Expr) string {
	if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
		s, _ := strconv.Unquote(l.Value)
		return s
	}
	return ""
}

// isWhy reports an assignment to a why variable or field.
func isWhy(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "why"
	case *ast.SelectorExpr:
		return x.Sel.Name == "why"
	}
	return false
}

func extract() (catalog, error) {
	keys := catalog{}
	add := func(s string) {
		if strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			keys[s] = s
		}
	}
	for _, base := range []string{"shell", "app", "core/permission", "plugins/sidecar", "core/credentials", "core/theme", "mesh"} {
		paths, err := filepath.Glob(filepath.Join("internal", base, "*.go"))
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			name := base + "/" + filepath.Base(path)
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			table := strings.Fields(tables[name])
			ast.Inspect(f, func(n ast.Node) bool {
				var id string
				switch x := n.(type) {
				case *ast.FuncDecl:
					id = x.Name.Name
				case *ast.ValueSpec:
					id = x.Names[0].Name
					if id == promptTables[name] && len(x.Values) == 1 {
						for _, row := range x.Values[0].(*ast.CompositeLit).Elts {
							add(literal(row.(*ast.CompositeLit).Elts[0]))
						}
						return false
					}
				case *ast.AssignStmt:
					// Why a terminal waits is kept in Chinese for paired
					// devices and translated by terminalWhy.
					if strings.HasPrefix(name, "shell/terminal") && name != "shell/terminal_remote.go" && slices.ContainsFunc(x.Lhs, isWhy) {
						for _, v := range x.Rhs {
							ast.Inspect(v, func(sub ast.Node) bool {
								if l, ok := sub.(*ast.BasicLit); ok {
									add(literal(l))
								}
								return true
							})
						}
						return false
					}
				case *ast.CallExpr:
					if len(x.Args) == 0 {
						break
					}
					switch fun := x.Fun.(type) {
					case *ast.Ident:
						key := literal(x.Args[0])
						switch fun.Name {
						case "tx":
							add(key)
						case "txAs":
							if len(x.Args) == 2 && key != "" {
								add(key + "##" + literal(x.Args[1]))
							}
						case "txn":
							if key != "" {
								add(key + "_one")
								add(key + "_other")
							}
						}
					case *ast.SelectorExpr:
						// Task alerts travel untranslated between devices.
						if base == "app" && (fun.Sel.Name == "alert" || fun.Sel.Name == "alertAbout" || fun.Sel.Name == "alertIssue" || fun.Sel.Name == "alertWaiting") {
							add(literal(x.Args[len(x.Args)-1]))
						}
					}
				}
				if slices.Contains(table, id) || name == "shell/status.go" && strings.HasPrefix(id, "word") {
					ast.Inspect(n, func(sub ast.Node) bool {
						if l, ok := sub.(*ast.BasicLit); ok {
							add(literal(l))
						}
						return true
					})
					return false
				}
				return true
			})
		}
	}
	for k := range keys {
		if source, _, two := strings.Cut(k, "##"); two {
			keys[k] = source
			continue
		}
		if strings.HasSuffix(k, "_one") || strings.HasSuffix(k, "_other") {
			keys[k] = k[:strings.LastIndexByte(k, '_')]
		}
	}
	return keys, nil
}

var format = regexp.MustCompile(`%%|%[-+#0]*[0-9]*(?:\.[0-9]+)?[a-zA-Z]`)

// spoken returns every Chinese string literal of the product's code. Text that
// is put in a variable and translated when shown (an error, a state, a name
// from a table) is not found by extract; a catalog may translate it as long as
// the code still has it.
func spoken() (catalog, error) {
	said := catalog{}
	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok {
				if s := literal(l); s != "" {
					said[s] = s
				}
			}
			return true
		})
		return nil
	})
	return said, err
}

func check(source, said, translated catalog, complete bool) error {
	for k, s := range source {
		v, ok := translated[k]
		if !ok && !complete {
			continue
		}
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("missing translation %q", k)
		}
		if !slices.Equal(format.FindAllString(s, -1), format.FindAllString(v, -1)) {
			return fmt.Errorf("placeholder mismatch %q: %q", k, v)
		}
	}
	for k := range translated {
		if _, ok := source[k]; ok {
			continue
		}
		s, ok := said[k]
		if !ok {
			return fmt.Errorf("unknown key %q", k)
		}
		if v := translated[k]; strings.TrimSpace(v) == "" || !slices.Equal(format.FindAllString(s, -1), format.FindAllString(v, -1)) {
			return fmt.Errorf("bad translation %q: %q", k, v)
		}
	}
	return nil
}

func run(mode string) error {
	keys, err := extract()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := filepath.Join(dir, "zh.json")
	switch mode {
	case "extract":
		return os.WriteFile(path, data, 0644)
	case "check":
	default:
		return fmt.Errorf("usage: go run ./tools/i18n [extract|check]")
	}
	zh, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, zh) {
		return fmt.Errorf("stale %s: run extract", path)
	}
	said, err := spoken()
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return err
	}
	if _, err = os.Stat(filepath.Join(dir, "en.json")); err != nil {
		return err
	}
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var words catalog
		if err = json.Unmarshal(b, &words); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if words == nil {
			return fmt.Errorf("%s: expected JSON object", p)
		}
		if err = check(keys, said, words, filepath.Base(p) == "en.json"); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	fmt.Printf("%d source keys, %d catalogs OK\n", len(keys), len(files))
	return nil
}
func main() {
	mode := "check"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	if err := run(mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
