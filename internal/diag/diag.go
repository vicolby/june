// Package diag is the one ruff-shaped vocabulary for findings, opt-outs, legacy matches and june's own failures and coverage notices.
package diag

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Severity ranks a diagnostic. Only an Error fails a check.
type Severity int

const (
	Error Severity = iota
	Warning
)

// Kind says what a diagnostic reports.
type Kind int

const (
	// Finding is a rule match on a touched line, rendered as file:line:col: CODE message.
	Finding Kind = iota
	// Failure is a june outcome that is not a finding, rendered as june: error: <Msg>, or june: warning: <Msg> at Warning severity.
	Failure
	// OptOut is an inline opt-out comment on a touched line, honoured or not, rendered like a finding.
	OptOut
	// Legacy is a rule match on an untouched line, listed as information only, rendered as legacy: file:line:col: CODE message.
	Legacy
	// Notice is june's own coverage note, never a rule's finding: a file it did not scan, a syntax error that limited the rules,
	// or a pull request that judged nothing. A notice with a File is located and rendered like a finding, under a Code in the june/ namespace.
	// One without a File has no location and is rendered like a failure, as june: <severity>: <Msg>.
	Notice
)

// located reports whether d points at a place in a file, which decides how most formats render it.
func (d Diagnostic) located() bool {
	switch d.Kind {
	case Failure:
		return false
	case Notice:
		return d.File != ""
	}
	return true
}

// Format selects the rendering of a diagnostic list.
type Format string

const (
	Text Format = "text"
	// GitHub is one GitHub Actions workflow command per diagnostic, followed by the plain text.
	GitHub Format = "github"
	// GitLab renders the plain text and a GitLab Code Quality report beside it.
	GitLab Format = "gitlab"
	// JSON is one JSON document of the diagnostics and the summary, and nothing else.
	JSON Format = "json"
	// SARIF is one SARIF 2.1.0 log, which GitHub code scanning accepts, and nothing else.
	SARIF Format = "sarif"
)

// ParseFormat reads a --format value.
func ParseFormat(s string) (Format, bool) {
	switch f := Format(s); f {
	case Text, GitHub, GitLab, JSON, SARIF:
		return f, true
	}
	return "", false
}

// GitLabReport is the path of the Code Quality report, which GitLab reads as a codequality artifact.
const GitLabReport = "gl-code-quality-report.json"

type Diagnostic struct {
	// File is the path the plain text and JSON print, relative to the working directory.
	// A Failure may carry the file it concerns, and its Code the rule, for JSON.
	File string
	// Path is File relative to the repository root, for the formats whose consumer reads it that way:
	// GitHub annotations, GitLab Code Quality and SARIF, and the fingerprints. Empty means File already is.
	Path      string
	Line, Col int
	Code      string
	Sev       Severity
	Kind      Kind
	Msg       string
	// Authored is the part of Msg that a person wrote: a rule's message, or an opt-out's reason. Fingerprints hash it
	// and nothing else of Msg, so june rewording its own text never changes one. Empty when Msg is all june's.
	Authored string
	// Note and URL are the rule's own note and url fields, for a finding. Empty when the rule has none.
	Note, URL string
	// ExampleList and ExampleIndex name the example a failure is about, as "valid" or "invalid" and its number from
	// one in that list. Empty and zero when it is about no example.
	ExampleList  string
	ExampleIndex int
}

// File is an extra artifact rendered beside the plain output.
type File struct {
	// Path is relative to the working directory, or absolute for a file the CI names.
	Path string
	Data []byte
	// Append adds Data to the file instead of replacing it.
	Append bool
}

// Render returns sorted diagnostics in f and carries no ANSI.
// Text is plain text followed by summary when it is not empty. GitHub prepends one workflow command per diagnostic to that text.
// GitLab returns that text and a Code Quality file. JSON and SARIF return one document and no text.
// The closed switch below is the only place a format is chosen.
func Render(ds []Diagnostic, summary string, f Format) (out []byte, files []File) {
	sorted := append([]Diagnostic(nil), ds...)
	sortDiagnostics(sorted)

	var b bytes.Buffer
	for _, d := range sorted {
		switch {
		case !d.located():
			fmt.Fprintf(&b, "june: %s: %s\n", d.Sev, escapeControls(d.Msg))
		case d.Kind == Legacy:
			fmt.Fprintf(&b, "legacy: %s:%d:%d: %s %s\n", escapeControls(d.File), d.Line, d.Col, escapeControls(d.Code), escapeControls(d.Msg))
		default:
			fmt.Fprintf(&b, "%s:%d:%d: %s %s\n", escapeControls(d.File), d.Line, d.Col, escapeControls(d.Code), escapeControls(d.Msg))
			if d.Kind == Finding {
				b.WriteString(indentedDetails(d))
			}
		}
	}
	if summary != "" {
		fmt.Fprintf(&b, "%s\n", escapeControls(summary))
	}
	switch f {
	case JSON:
		return jsonReport(sorted, summary), nil
	case SARIF:
		return sarifReport(sorted, summary), nil
	case GitHub:
		// Commands lead so the text still ends with the summary line, as the plain text does.
		var a bytes.Buffer
		for _, d := range sorted {
			a.WriteString(annotation(d))
		}
		return append(a.Bytes(), b.Bytes()...), nil
	case GitLab:
		return b.Bytes(), []File{{Path: GitLabReport, Data: codeQuality(sorted)}}
	default: // Text, and "" before a caller has chosen one.
		return b.Bytes(), nil
	}
}

// indentedDetails is the rule's note and url under a finding, one indented line each, so the finding line itself stays machine-readable.
// A multi-line note continues on indented lines.
func indentedDetails(d Diagnostic) string {
	var b strings.Builder
	if d.Note != "" {
		lines := strings.Split(strings.TrimSpace(d.Note), "\n")
		for i, l := range lines {
			prefix := "        "
			if i == 0 {
				prefix = "  note: "
			}
			fmt.Fprintf(&b, "%s%s\n", prefix, escapeControls(strings.TrimRight(l, " \t\r")))
		}
	}
	if d.URL != "" {
		fmt.Fprintf(&b, "  url: %s\n", escapeControls(d.URL))
	}
	return b.String()
}

// annotation is a GitHub Actions workflow command for d, ending in a newline.
// A failure or an unlocated notice has no location, so it is annotated without a file.
// Legacy matches and opt-outs are information, so they are notices; a june notice carries its own severity.
func annotation(d Diagnostic) string {
	level := "notice"
	if d.Kind == Failure || d.Kind == Finding || d.Kind == Notice {
		level = d.Sev.String()
	}
	if !d.located() {
		return fmt.Sprintf("::%s title=june::%s\n", level, commandData(d.Msg))
	}
	msg := commandData(d.Msg)
	if d.Note != "" {
		lines := strings.Split(strings.TrimSpace(d.Note), "\n")
		for i, line := range lines {
			lines[i] = commandData(line)
		}
		msg += "%0Anote: " + strings.Join(lines, "%0A")
	}
	if d.URL != "" {
		msg += "%0Aurl: " + commandData(d.URL)
	}
	return fmt.Sprintf("::%s file=%s,line=%d,col=%d,title=%s::%s\n", level,
		commandProperty(cmp.Or(d.Path, d.File)), d.Line, d.Col, commandProperty(d.Code), msg)
}

// commandData escapes a workflow command message after control characters are made visible.
func commandData(s string) string {
	return strings.ReplaceAll(escapeControls(s), "%", "%25")
}

// commandProperty also escapes the characters that separate properties.
func commandProperty(s string) string {
	return strings.NewReplacer(":", "%3A", ",", "%2C").Replace(commandData(s))
}

// codeQuality renders findings, opt-outs and located notices as a GitLab Code Quality report.
// Legacy matches, failures and unlocated notices are information or have no location, so they stay out.
// A fingerprint hashes the repository-root path, rule, authored text and the ordinal among identical ones in sorted order,
// so it survives edits that only move a finding to another line, and a run from any directory gives the same one.
func codeQuality(sorted []Diagnostic) []byte {
	type lines struct {
		Begin int `json:"begin"`
	}
	type location struct {
		Path  string `json:"path"`
		Lines lines  `json:"lines"`
	}
	type content struct {
		Body string `json:"body"`
	}
	type entry struct {
		Description string   `json:"description"`
		CheckName   string   `json:"check_name"`
		Fingerprint string   `json:"fingerprint"`
		Severity    string   `json:"severity"`
		Location    location `json:"location"`
		Content     *content `json:"content,omitempty"`
	}
	prints := fingerprints(sorted)
	report := []entry{}
	for i, d := range sorted {
		if !d.located() || d.Kind == Legacy {
			continue
		}
		e := entry{
			Description: d.Msg,
			CheckName:   d.Code,
			Fingerprint: prints[i],
			Severity:    codeQualitySeverity(d),
			Location:    location{Path: cmp.Or(d.Path, d.File), Lines: lines{Begin: d.Line}},
		}
		if body := strings.TrimSpace(strings.TrimSpace(d.Note) + "\n\n" + d.URL); body != "" {
			e.Content = &content{Body: body}
		}
		report = append(report, e)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		panic("diag: code quality report is not marshalable: " + err.Error()) // strings and ints always marshal
	}
	return append(data, '\n')
}

// fingerprints hashes each diagnostic's repository-root path, rule, authored text and ordinal among identical ones
// in sorted order. Nothing june words itself is hashed, and nothing that depends on the working directory.
func fingerprints(sorted []Diagnostic) []string {
	type key struct{ file, code, authored string }
	seen := map[key]int{}
	out := make([]string, len(sorted))
	for i, d := range sorted {
		file := cmp.Or(d.Path, d.File)
		k := key{file, d.Code, d.Authored}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", file, d.Code, d.Authored, seen[k])))
		seen[k]++
		out[i] = hex.EncodeToString(sum[:])
	}
	return out
}

// codeQualitySeverity maps a diagnostic to a Code Quality severity: an error is major, a warning minor, an opt-out info.
func codeQualitySeverity(d Diagnostic) string {
	switch {
	case d.Kind == OptOut:
		return "info"
	case d.Sev == Error:
		return "major"
	}
	return "minor"
}

func escapeControls(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsControl(r) {
			quoted := strconv.QuoteRune(r)
			b.WriteString(quoted[1 : len(quoted)-1])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sortDiagnostics(ds []Diagnostic) {
	sort.SliceStable(ds, func(i, j int) bool { return less(ds[i], ds[j]) })
}

func less(a, b Diagnostic) bool {
	if ka, kb := a.Kind.rank(), b.Kind.rank(); ka != kb {
		// Legacy information always closes the list; otherwise opt-outs and failures lead findings.
		if a.Kind == Legacy || b.Kind == Legacy {
			return b.Kind == Legacy
		}
		return ka > kb
	}
	if a.File != b.File {
		return a.File < b.File
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.Col != b.Col {
		return a.Col < b.Col
	}
	if a.Code != b.Code {
		return a.Code < b.Code
	}
	return a.Msg < b.Msg
}

// rank orders kinds in a list: higher leads. A notice sorts with findings, by location.
func (k Kind) rank() Kind {
	if k == Notice {
		return Finding
	}
	return k
}
