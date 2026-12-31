package server

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/copyquery"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// exportSchemaVersion is the JSON export's schema_version, bumped when a
// row field changes meaning.
const exportSchemaVersion = 2

// exportRow is one copy in an export file: what GET /api/library answers for it, with
// its two pages. The nil fields leave out of wire.Copy what only an open page needs.
type exportRow struct {
	Dismissal *wire.CopyDismissal `json:"dismissal,omitempty"`
	ID        *struct{}           `json:"id,omitempty"`
	StateSeq  *struct{}           `json:"state_seq,omitempty"`
	Version   *struct{}           `json:"version,omitempty"`
	Grab      *struct{}           `json:"grab,omitempty"`
	ArrURL    string              `json:"arr_url,omitzero"`
	SeaDexURL string              `json:"seadex_url,omitzero"`
	wire.Copy
	Special bool `json:"special"`
}

// libraryExport answers GET /api/library/export. The rows are read out
// of the transaction before the first byte goes out.
func (rd *Reads) libraryExport(w http.ResponseWriter, req *http.Request, c httpwire.Call[none, wire.LibraryExportQuery, none, none]) error {
	q := &c.Query
	file := exportFile{at: rd.now()}
	err := rd.Store.View(req.Context(), func(r *store.ReadTx) error {
		lib, rerr := rd.readLibrary(req.Context(), r, &q.LibraryFilters, q.Sort)
		if rerr != nil {
			return rerr
		}
		items, rerr := rd.arrItems(r)
		if rerr != nil {
			return rerr
		}
		if rerr := file.restsOn(rd.Runs, r); rerr != nil {
			return rerr
		}
		match := copyquery.Export(lib.rows, &lib.q, q.WithHidden != nil)
		rows := make([]exportRow, len(match))
		file.rows = rows
		for i := range match {
			k := rowKey(&match[i])
			cp := lib.copies[k]
			it := cmp.Or(items[arrItem{k.Arr, cp.Item}], &library.Item{})
			rows[i] = exportRow{
				Copy: projectCopy(k, &cp, it.AltTitles, nil), Dismissal: lib.dismissal(k),
				ArrURL: link(it.ArrURL), Special: match[i].Special,
			}
			if cp.Judged.Verdict != string(wire.VerdictNotOnSeaDex) {
				rows[i].SeaDexURL = seadex.EntryURL(k.AniListID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	body, ctype, err := file.encode(q.Format)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", `attachment; filename="`+file.name(q.Format)+`"`)
	_, err = w.Write(body)
	return err
}

// exportFile is what an export file says: the copies, when it was made, the last full check
// that compared the library, a later one that ran to its end and compared nothing, and when
// the last whole one ended, zero where nothing tells or, with never, for none.
type exportFile struct {
	at, whole   time.Time
	last, later *passes.Record
	rows        []exportRow
	never       bool
}

// restsOn reads what checks f's copies are from.
func (f *exportFile) restsOn(runs *passes.Tables, r *store.ReadTx) error {
	fulls, err := runs.Fulls(r)
	if err != nil {
		return err
	}
	for i := range fulls {
		c := &fulls[i]
		if c.Compared {
			f.last = c
			break
		}
		if f.later == nil && c.RanToEnd() {
			f.later = c
		}
	}
	f.whole, f.never, err = runs.LastWhole(r)
	return err
}

// exportCheck is a full check as the JSON tells it.
type exportCheck struct {
	Ended   time.Time        `json:"ended"`
	Outcome passes.Result    `json:"outcome"`
	Reasons []string         `json:"reasons,omitempty"`
	Missing []passes.Missing `json:"missing,omitempty"`
}

func exportCheckOf(c *passes.Record) *exportCheck {
	if c == nil {
		return nil
	}
	return &exportCheck{Ended: c.At.UTC(), Outcome: c.Result, Reasons: c.Reasons, Missing: c.Missing}
}

// name tells the times too, since a CSV has no other place for them.
func (f *exportFile) name(format wire.ExportFormat) string {
	const layout = "2006-01-02T1504Z"
	name := "seadex-scout-library-" + f.at.UTC().Format(layout)
	if f.last != nil {
		name += "-full-check-" + f.last.At.UTC().Format(layout)
		if f.last.Result != passes.ResultOK {
			name += "-partial"
		}
	}
	return name + "." + string(format)
}

// says is what the copies rest on, in a few sentences.
func (f *exportFile) says() string {
	when := func(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }
	var out []string
	add := func(words ...string) { out = append(out, strings.Join(words, "")) }
	one := "A later one"
	switch {
	case f.last != nil:
		add("The last full check ended ", when(f.last.At), ".")
		if lacked, many := passes.MissingWords(f.last.Missing); many {
			add("It could not read ", lacked, ", which stand as they were last read.")
		} else if lacked != "" {
			add("It could not read ", lacked, ", which stands as it was last read.")
		}
	case f.whole.IsZero() && !f.never:
		add("When the last full check ended is not known any more.")
	default:
		one = "The last one"
	}
	switch {
	case f.never:
		add("No whole check has ended yet.")
	case !f.whole.IsZero() && (f.last == nil || f.last.Result != passes.ResultOK):
		add("The last whole one ended ", when(f.whole), ".")
	}
	if f.later != nil {
		if lacked, _ := passes.MissingWords(f.later.Missing); lacked != "" {
			add(one, " ended ", when(f.later.At), " and compared nothing, because it could not read ", lacked, ".")
		} else {
			add(one, " failed at ", when(f.later.At), ".")
		}
	}
	return strings.Join(out, " ")
}

func (f *exportFile) encode(format wire.ExportFormat) (body []byte, ctype string, err error) {
	switch format {
	case wire.ExportJSON:
		body, err = json.MarshalIndent(struct {
			LastCheck      *exportCheck `json:"last_check,omitempty"`
			LaterCheck     *exportCheck `json:"later_check,omitempty"`
			GeneratedAt    time.Time    `json:"generated_at"`
			LastWholeCheck time.Time    `json:"last_whole_check,omitzero"`
			Copies         []exportRow  `json:"copies"`
			SchemaVersion  int          `json:"schema_version"`
		}{exportCheckOf(f.last), exportCheckOf(f.later), f.at.UTC(), f.whole.UTC(), f.rows, exportSchemaVersion}, "", "  ")
		return body, "application/json", err
	case wire.ExportCSV:
		body, err = exportCSV(f.rows)
		return body, "text/csv; charset=utf-8", err
	case wire.ExportMarkdown:
		return f.markdown(), "text/markdown; charset=utf-8", nil
	}
	return nil, "", &httpwire.Error{Code: wire.CodeBadQuery, Message: "unknown export format"}
}

// --- What the two tables say of a copy ---

// bestGroups is a release for each group SeaDex recommends, those without a note first,
// since they win where a group has two.
func bestGroups(c *wire.Copy) []*wire.SeaDexRelease {
	var out []*wire.SeaDexRelease
	for _, noted := range []bool{false, true} {
		for i := range c.SeaDex {
			r := &c.SeaDex[i]
			if r.Best && len(r.Notes) > 0 == noted && !slices.ContainsFunc(out, func(o *wire.SeaDexRelease) bool { return strings.EqualFold(o.Group, r.Group) }) {
				out = append(out, r)
			}
		}
	}
	return out
}

func anyNote(bests []*wire.SeaDexRelease) bool {
	return slices.ContainsFunc(bests, func(b *wire.SeaDexRelease) bool { return len(b.Notes) > 0 })
}

// linkedBests is each page of a release SeaDex recommends that has no note, once.
func linkedBests(c *wire.Copy) []*wire.SeaDexRelease {
	var out []*wire.SeaDexRelease
	for i := range c.SeaDex {
		r := &c.SeaDex[i]
		if r.Best && r.URL != "" && len(r.Notes) == 0 && !slices.ContainsFunc(out, func(o *wire.SeaDexRelease) bool { return o.URL == r.URL }) {
			out = append(out, r)
		}
	}
	return out
}

// episodeLabel is eps as S01E01-E13, S02E01: a run for each stretch of one season.
func episodeLabel(eps []wire.EpisodeRef) string {
	var runs []string
	for i := 0; i < len(eps); {
		end := i
		for end+1 < len(eps) && eps[end+1].Season == eps[i].Season && eps[end+1].Episode == eps[end].Episode+1 {
			end++
		}
		run := fmt.Sprintf("S%02dE%02d", eps[i].Season, eps[i].Episode)
		if end > i {
			run += fmt.Sprintf("-E%02d", eps[end].Episode)
		}
		runs, i = append(runs, run), end+1
	}
	return strings.Join(runs, ", ")
}

// scopeCode is s by its number or its episodes, else by its kind.
func scopeCode(s *wire.CopyScope) string {
	switch {
	case s.Kind == wire.ScopeSeason:
		return "S" + strconv.FormatInt(int64(s.Season), 10)
	case s.Kind == wire.ScopeEpisodes && len(s.Episodes) > 0:
		return episodeLabel(s.Episodes)
	}
	return string(s.Kind)
}

// joined is each of in by of, in one cell.
func joined[T any](in []T, sep string, of func(T) string) string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = of(v)
	}
	return strings.Join(out, sep)
}

// --- CSV: a line for each copy, as codes ---

var csvHeader = []string{
	"al_id", "arr", "title", "verdict", "action", "hidden_reason", "monitored", "special", "change",
	"scope", "missing", "groups", "revision", "newest_revision", "seadex_best", "notes", "hidden_animebytes",
	"upgrade_group", "upgrade_tracker", "upgrade_url", "upgrade_revision", "upgrade_kind", "upgrade_resolution",
	"upgrade_dual_audio", "upgrade_bytes", "upgrade_current_bytes",
	"matched_by", "by_size", "approx", "reason", "arr_url", "seadex_url", "release_urls",
}

func csvCells(r *exportRow) []string {
	bests, hidden := bestGroups(&r.Copy), ""
	if r.HiddenAnimeBytes > 0 {
		hidden = strconv.FormatInt(int64(r.HiddenAnimeBytes), 10)
	}
	plain := func(s string) string { return strings.ReplaceAll(s, ";", ",") } // a cell separates by ;
	notes := ""
	if anyNote(bests) {
		notes = joined(bests, "; ", func(b *wire.SeaDexRelease) string {
			return cmp.Or(joined(b.Notes, ", ", func(n wire.ReleaseNote) string { return string(n) }), "none")
		})
	}
	return slices.Concat([]string{
		strconv.FormatInt(int64(r.ALID), 10), string(r.Arr), plain(r.Title), string(r.Verdict), string(r.Action),
		string(r.HiddenReason), yesNoOf(r.Monitored), yesNo(r.Special), string(r.LastChange),
		scopeCode(&r.Scope), episodeLabel(r.Scope.Missing), joined(r.Holds.Groups, "; ", plain),
		r.Holds.Revision, r.Holds.NewestRevision,
		joined(bests, "; ", func(b *wire.SeaDexRelease) string { return plain(b.Group) }), notes, hidden,
	}, upgradeCells(r.Upgrade), []string{
		string(r.MatchedBy), yesNo(r.BySize), yesNo(r.Approx),
		cmp.Or(r.Withheld, string(r.PlaceCause), r.KeptReason, r.Filter, r.ActionReason),
		r.ArrURL, r.SeaDexURL, joined(linkedBests(&r.Copy), " ", func(b *wire.SeaDexRelease) string { return b.URL }),
	})
}

func upgradeCells(u *wire.CopyUpgrade) []string {
	if u == nil {
		return make([]string, 9)
	}
	size := func(n wire.ByteSize) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(int64(n), 10)
	}
	return []string{u.Group, u.Tracker, u.URL, u.Revision, u.Kind, u.Resolution, yesNo(u.DualAudio), size(u.Bytes), size(u.CurrentBytes)}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// yesNoOf is yesNo of b, empty where it is not known.
func yesNoOf(b *bool) string {
	if b == nil {
		return ""
	}
	return yesNo(*b)
}

// harmless keeps a spreadsheet from running s as a formula: a title or a group is a
// stranger's text (https://owasp.org/www-community/attacks/CSV_Injection).
func harmless(s string) string {
	if first, _ := utf8.DecodeRuneInString(s); s != "" && strings.ContainsRune("=+-@\t\r\n＝＋－＠", first) {
		return "'" + s
	}
	return s
}

func exportCSV(rows []exportRow) ([]byte, error) {
	var b bytes.Buffer
	cw := csv.NewWriter(&b)
	cw.UseCRLF = true
	_ = cw.Write(csvHeader)
	for i := range rows {
		cells := csvCells(&rows[i])
		for n := range cells {
			cells[n] = harmless(cells[n])
		}
		_ = cw.Write(cells)
	}
	cw.Flush()
	return b.Bytes(), cw.Error()
}

// --- Markdown: a table for each judgement, in words ---

// markdownOrder is the judgements with the most to do first.
var markdownOrder = []wire.Verdict{
	wire.VerdictHaveUnlisted, wire.VerdictHaveAlt, wire.VerdictHaveOlderRevision, wire.VerdictUnverified, wire.VerdictUnattributed,
	wire.VerdictWithheld, wire.VerdictNoFile, wire.VerdictHaveBest, wire.VerdictNotOnSeaDex, "",
}

const markdownKey = "## Words\n\n" +
	"Scope: `S2` is a season, `S01E01-E13` are these episodes alone, `Whole series` is every season you have, `Film` is a film in Radarr, " +
	"and `Among the specials` is a film or special that Sonarr keeps among the specials of a series, where nothing says which one it is. In brackets: " +
	"`approx` means that the judgement is over several seasons or groups together, or over all specials, so it can be another one for a single part. " +
	"`missing` names the episodes without a file. `revision v1, SeaDex v2` is the newest you hold of the group and the newest SeaDex lists. " +
	"`by file size` means that the exact sizes tell the release, which can be by the same group as the best one. " +
	"`mixed` means files of several groups, none of them a best one. `theoretical` means that SeaDex names only a release nobody made yet, " +
	"and `incomplete` that its entry is not finished. `kept` is a judgement of an earlier check.\n\n" +
	"SeaDex best: `(24 GB for 12 GB)` beside a group is the size of the whole recommended download, " +
	"and of your files that it takes the place of where that is known.\n\n" +
	"Notes: one for each group under SeaDex best, in the same order, `-` for none. SeaDex marks a release `broken` or `incomplete`. " +
	"`url error` is an address in SeaDex's record that is no page of its tracker, `unknown tracker` a tracker that this version does not know, " +
	"`unobtainable` a release without a usable link or on a tracker you do not use, and `filtered` one with a tag that you keep out. " +
	"A release with a note has no link here. `(2 best hidden: animebytes)` counts the best releases left out because AnimeBytes is off.\n"

// markdownSays is what each judgement means, under its heading.
var markdownSays = map[wire.Verdict]string{
	wire.VerdictHaveUnlisted: "SeaDex lists your release neither as a best one nor as an alternative.",
	wire.VerdictHaveAlt:      "SeaDex lists your release as an alternative and recommends another one.",
	wire.VerdictHaveOlderRevision: "You have a release of a recommended group, and SeaDex lists a newer one of the same group: " +
		"a higher version, a PROPER or a REPACK.",
	wire.VerdictUnverified: "It is not known whether your release is a best one: the group of a file or of the SeaDex release is unknown, " +
		"or the files could not be read.",
	wire.VerdictUnattributed: "Nothing says which episode in Sonarr this film or special is, so it is not compared. " +
		"The groups are those of everything among the specials of the series.",
	wire.VerdictWithheld: "Not compared, because it is not certain that this entry belongs to the series. The notes say why.",
	wire.VerdictNoFile: "You have no file for this. Either it is missing, or Sonarr keeps the files under another season " +
		"than SeaDex's entry is mapped to.",
	wire.VerdictHaveBest:    "You have a release that SeaDex recommends.",
	wire.VerdictNotOnSeaDex: "Anime in your library that SeaDex has no entry for, or none for the files you have.",
	"":                      "Left out of the comparison. The notes say why.",
}

func (f *exportFile) markdown() []byte {
	var b bytes.Buffer
	b.WriteString("# The library against SeaDex\n\nMade " + f.at.UTC().Format("2006-01-02 15:04 UTC") + ". " + f.says() + "\n\n")
	tables := map[wire.Verdict][]string{}
	for i := range f.rows {
		v := f.rows[i].Verdict
		tables[v] = append(tables[v], markdownLine(&f.rows[i]))
	}
	b.WriteString("| Judgement | Copies |\n| --- | --- |\n")
	for _, v := range markdownOrder {
		if v != "" || len(tables[v]) > 0 {
			fmt.Fprintf(&b, "| %s | %d |\n", markdownHeading(v), len(tables[v]))
		}
	}
	b.WriteString("\n")
	for _, v := range markdownOrder {
		if len(tables[v]) > 0 {
			fmt.Fprintf(&b, "## %s (%d)\n\n%s\n\n| Title | Scope | Your group | SeaDex best | Notes | Links |\n| --- | --- | --- | --- | --- | --- |\n%s\n",
				markdownHeading(v), len(tables[v]), markdownSays[v], strings.Join(tables[v], ""))
		}
	}
	b.WriteString(markdownKey)
	return b.Bytes()
}

func markdownHeading(v wire.Verdict) string { return cmp.Or(v.Label(), "Hidden") }

func markdownLine(r *exportRow) string {
	groups := strings.Join(r.Holds.Groups, ", ")
	if groups == "" && r.Verdict == wire.VerdictUnverified {
		groups = "unknown"
	}
	bests := bestGroups(&r.Copy)
	best := cmp.Or(joined(bests, ", ", func(b *wire.SeaDexRelease) string {
		return groupEscaper.Replace(cell(b.Group)) + sizeNote(r.Upgrade, b.Group)
	}), "-")
	if r.HiddenAnimeBytes > 0 {
		best += fmt.Sprintf(" (%d best hidden: animebytes)", r.HiddenAnimeBytes)
	}
	return "| " + strings.Join([]string{
		cell(r.Title), cell(scopeCell(r)), cmp.Or(cell(groups), "-"), best, cell(notesCell(r, bests)), linksCell(r),
	}, " | ") + " |\n"
}

// sizeNote is what u downloads and what that replaces, beside the group it is of.
func sizeNote(u *wire.CopyUpgrade, group string) string {
	switch {
	case u == nil || u.Bytes == 0 || !strings.EqualFold(u.Group, group):
		return ""
	case u.CurrentBytes == 0:
		return " (" + sizeText(u.Bytes) + ")"
	}
	return " (" + sizeText(u.Bytes) + " for " + sizeText(u.CurrentBytes) + ")"
}

// sizeText is n as the web UI's fileSize words it.
func sizeText(n wire.ByteSize) string {
	size, unit := float64(n)/(1<<20), " MB"
	if n >= 1<<30 {
		size, unit = size/(1<<10), " GB"
	}
	return strings.TrimSuffix(strconv.FormatFloat(size, 'f', 1, 64), ".0") + unit
}

// scopeCell is the scope with what is to know of it in brackets.
func scopeCell(r *exportRow) string {
	var notes []string
	if r.Holds.NewestRevision != "" {
		notes = append(notes, "revision "+r.Holds.Revision+", SeaDex "+r.Holds.NewestRevision)
	}
	if len(r.Scope.Missing) > 0 {
		notes = append(notes, "missing "+episodeLabel(r.Scope.Missing))
	}
	if r.Approx {
		notes = append(notes, "approx")
	}
	if r.BySize && r.Verdict == wire.VerdictHaveAlt {
		notes = append(notes, "by file size")
	}
	switch r.Action {
	case wire.ActionMixedGroupManual:
		notes = append(notes, "mixed")
	case wire.ActionTheoreticalBest:
		notes = append(notes, "theoretical")
	case wire.ActionIncomplete:
		notes = append(notes, "incomplete")
	default:
	}
	if r.Shape == wire.ShapeKept {
		notes = append(notes, "kept")
	}
	label := scopeCode(&r.Scope)
	if word := r.Scope.Kind.Label(); label == string(r.Scope.Kind) && word != "" {
		label = word
	}
	label = cmp.Or(label, "-")
	if len(notes) == 0 {
		return label
	}
	return label + " (" + strings.Join(notes, ", ") + ")"
}

// notesCell is what is wrong with each of bests by its place, since a group's name can
// read like a note, or why the copy is not compared.
func notesCell(r *exportRow, bests []*wire.SeaDexRelease) string {
	switch {
	case r.HiddenReason != "":
		return r.HiddenReason.Label()
	case len(r.SeriesAniListIDs) > 0:
		ids := joined(r.SeriesAniListIDs, ", ", func(id wire.SafeInt) string { return strconv.FormatInt(int64(id), 10) })
		return fmt.Sprintf("Sonarr links this series to AniList %s, not to this entry's %d, so it is not compared.", ids, r.ALID)
	case r.PlaceCause.Order():
		return "Sonarr numbers this series in " + cmp.Or(r.OrderName, "another order") + ", where this entry's episodes are not found."
	case !anyNote(bests):
		return "-"
	}
	return joined(bests, "; ", func(b *wire.SeaDexRelease) string { return cmp.Or(joined(b.Notes, ", ", wire.ReleaseNote.Label), "-") })
}

func linksCell(r *exportRow) string {
	var links []string
	if r.ArrURL != "" {
		links = append(links, markdownLink(string(r.Arr), r.ArrURL))
	}
	if r.SeaDexURL != "" {
		links = append(links, markdownLink("seadex", r.SeaDexURL))
	}
	for _, b := range linkedBests(&r.Copy) {
		links = append(links, markdownLink(cmp.Or(b.Tracker, "link"), b.URL))
	}
	return cmp.Or(strings.Join(links, " · "), "-")
}

// cellEscaper writes what has a meaning in a table's cell as entities, which a backslash
// already in the text cannot undo.
var cellEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `\`, "&#92;", "|", "&#124;", "[", "&#91;", "]", "&#93;")

// groupEscaper writes what the column of the best groups separates and adds by itself.
var groupEscaper = strings.NewReplacer(",", "&#44;", "(", "&#40;", ")", "&#41;")

func cell(s string) string { return cellEscaper.Replace(textsafe.SanitizeSingleLine(s)) }

// markdownLink links to, which link has vouched for.
func markdownLink(label, to string) string {
	var b strings.Builder
	for _, r := range logattr.EscapeLinkDestination(to) {
		if !textsafe.IsUnsafeNonASCII(r) {
			b.WriteRune(r)
			continue
		}
		for _, c := range []byte(string(r)) {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return "[" + cell(label) + "](" + b.String() + ")"
}
