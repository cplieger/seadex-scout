package release

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"

	"github.com/cplieger/releasename"
	"github.com/cplieger/releasename/upstream"
)

// Source is the family of the source a name states, "" for none, in the word
// Sonarr and Radarr read it back from.
type Source string

// The source families.
const (
	SourceBluray Source = "BluRay"
	SourceWebDL  Source = "WEB-DL"
	SourceWebRip Source = "WEBRip"
	SourceTV     Source = "HDTV"
	SourceDVD    Source = "DVD"
)

// families holds no pre-release source (Cam, Telesync), which no title here
// names.
var families = map[releasename.Source]Source{
	releasename.BluRay: SourceBluray, releasename.BDRip: SourceBluray, releasename.BRRip: SourceBluray,
	releasename.WebDL: SourceWebDL, releasename.WebRip: SourceWebRip,
	releasename.HDTV: SourceTV, releasename.SDTV: SourceTV, releasename.PDTV: SourceTV,
	releasename.DSR: SourceTV, releasename.TVRip: SourceTV, releasename.RawHD: SourceTV,
	releasename.DVDSource: SourceDVD, releasename.DVDR: SourceDVD, releasename.Regional: SourceDVD,
}

// Words are the facts release names state beside their resolution and source,
// each in the spelling scene names use, "" where the names state none or
// contradict each other.
type Words struct {
	Service string // CR, NF, AMZN and the like, beside a web source alone
	Video   string // AV1, x265, x264
	Depth   string // 10bit
	Audio   string // FLAC, Opus, AAC, EAC3, AC3, DTS, TrueHD
}

// word is one spelling and the pattern that states it; in a list the first
// that matches a name is the name's.
type word struct {
	re   *regexp.Regexp
	text string
}

// lettered matches pattern with no letter beside it but the x of a count, as in
// 2xFLAC, so Octopus names no Opus.
func lettered(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL]|\dx)(?:` + pattern + `)(?:$|[^\pL])`)
}

// edged matches pattern as a token of its own.
func edged(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:` + pattern + `)(?:$|[^\pL\pN])`)
}

// What the shared reader does not read.
var (
	depthWords = []word{{edged(`10[ .\-]?bits?|(?:hi|ma|main)10p?`), "10bit"}}
	audioWords = []word{
		{lettered(`truehd`), "TrueHD"},
		{lettered(`flac`), "FLAC"},
		{lettered(`opus`), "Opus"},
		{edged(`dts(?:[ \-.]?hd)?(?:[ \-.]?ma)?`), "DTS"},
		{lettered(`e-?ac-?3|ddp`), "EAC3"},
		{edged(`ac-?3`), "AC3"},
		{lettered(`aac`), "AAC"},
	}
	encoderWords = []word{
		{edged(`crf[\s._-]?\d+`), "crf"},
		{edged(`\d+[\s._-]?[km]bps`), "bitrate"},
		{edged(`encode[ds]?`), "encode"},
	}
	// remuxNoted is a remux in the notes' sentences, where the arrs' own pattern,
	// made for names, misses the word at a line's start and in its other forms.
	remuxNoted = edged(`(?:bd[\s._-]?)?(?:pre|re)mux(?:e[ds])?`)
)

func wordOf(name string, words []word) string {
	for _, w := range words {
		if w.re.MatchString(name) {
			return w.text
		}
	}
	return ""
}

func videoWord(c releasename.Codec) string {
	switch {
	case c&releasename.CodecAV1 != 0:
		return "AV1"
	case c&releasename.CodecH265 != 0:
		return "x265"
	case c&releasename.CodecH264 != 0:
		return "x264"
	}
	return ""
}

// grammar is Radarr's for a film's names and Sonarr's for any other.
func grammar(film bool) releasename.Kind {
	if film {
		return releasename.Movie
	}
	return releasename.Episode
}

// reading is what one name states, each field zero where it states nothing.
type reading struct {
	words      Words
	source     Source
	resolution string
	encoder    string // an encoder's mark beside the codec
	revision   Revision
	remux      bool
}

func read(name string, film bool) reading {
	p := upstream.Parse(name, grammar(film))
	got := reading{
		revision: revisionOf(name, p.Revision), source: families[p.Source], remux: p.Remux,
		words:   Words{Service: p.Service, Video: videoWord(p.Codec), Depth: wordOf(name, depthWords), Audio: wordOf(name, audioWords)},
		encoder: wordOf(name, encoderWords),
	}
	if p.Resolution != 0 {
		got.resolution = strconv.Itoa(int(p.Resolution)) + "p"
	}
	if p.Source == releasename.BDRip || p.Source == releasename.BRRip {
		got.encoder = cmp.Or(got.encoder, "encode")
	}
	return got
}

// Reader reads the file names of one release, each name and folder once.
type Reader struct {
	have map[string]reading
	film bool
}

// NewReader returns a Reader of a film's names, or of any other's.
func NewReader(film bool) *Reader { return &Reader{film: film, have: map[string]reading{}} }

// path is what the file or folder at name states itself, and for what it leaves
// out, the folder it is in: a remux only where it names no other source. A
// revision is never a folder's.
func (r *Reader) path(name string) reading {
	if have, ok := r.have[name]; ok {
		return have
	}
	i := strings.LastIndexAny(name, `/\`)
	got := read(name[i+1:], r.film)
	if i > 0 {
		in := r.path(name[:i])
		got.words = Words{
			Service: cmp.Or(got.words.Service, in.words.Service), Video: cmp.Or(got.words.Video, in.words.Video),
			Depth: cmp.Or(got.words.Depth, in.words.Depth), Audio: cmp.Or(got.words.Audio, in.words.Audio),
		}
		got.remux = got.remux || in.remux && (got.source == "" || got.source == in.source)
		got.source, got.resolution = cmp.Or(got.source, in.source), cmp.Or(got.resolution, in.resolution)
		got.encoder = cmp.Or(got.encoder, in.encoder)
	}
	r.have[name] = got
	return got
}

// Revision is the revision the file at path states in its own name.
func (r *Reader) Revision(path string) Revision { return r.path(path).revision }

// stated is what names state together: the resolution, source and words of most of
// them, a remux where more state one than an encode, and else an encode where any
// has a codec or an encoder's mark.
func stated(names []reading) Release {
	var r Release
	mark, remuxes, encodes := "", 0, 0
	for i := range names {
		n := &names[i]
		r.Codec = cmp.Or(r.Codec, n.words.Video)
		own := cmp.Or(n.words.Video, n.encoder)
		mark = cmp.Or(mark, own)
		switch {
		case n.remux:
			remuxes++
		case own != "":
			encodes++
		}
	}
	r.Resolution = most(names, func(n *reading) string { return n.resolution })
	r.Source = most(names, func(n *reading) Source { return n.source })
	r.Words = Words{
		Service: most(names, func(n *reading) string { return n.words.Service }),
		Video:   most(names, func(n *reading) string { return n.words.Video }),
		Depth:   most(names, func(n *reading) string { return n.words.Depth }),
		Audio:   most(names, func(n *reading) string { return n.words.Audio }),
	}
	r.Codec = cmp.Or(r.Words.Video, r.Codec)
	switch {
	case remuxes > encodes:
		r.Kind, r.Reason = KindRemux, "name/notes marker: remux"
	case mark != "":
		r.Kind, r.Reason = KindEncode, "encoder marker: "+mark
	default:
		r.Kind, r.Reason = KindUnknown, "no remux or encode marker"
	}
	return r
}

// most is the one value at least half of names state, "" with none or two.
func most[T ~string](names []reading, of func(*reading) T) T {
	counts := map[T]int{}
	for i := range names {
		counts[of(&names[i])]++
	}
	var one T
	for v, n := range counts {
		switch {
		case v == "" || 2*n < len(names):
		case one != "":
			return ""
		default:
			one = v
		}
	}
	return one
}

// Classify converts raw release material into a normalized Release. It never
// errors: an unclassifiable release is KindUnknown with a recorded reason. The
// names win over the notes, which give only a kind and a codec the names leave
// out: they are the whole entry's, so a resolution there is another release's.
// An arr's measured codec wins over both. DualAudio passes through: text is
// never evidence for it.
func (r *Reader) Classify(in *Input) Release {
	names := make([]reading, len(in.Names))
	for i, name := range in.Names {
		names[i] = r.path(name)
	}
	rel := stated(names)
	if in.Notes != "" && (rel.Codec == "" || rel.Kind == KindUnknown) {
		var lines []reading
		for line := range strings.Lines(in.Notes) {
			one := read(line, r.film)
			one.remux = one.remux || remuxNoted.MatchString(line)
			lines = append(lines, one)
		}
		notes := stated(lines)
		rel.Codec = cmp.Or(rel.Codec, notes.Codec)
		if rel.Kind == KindUnknown {
			rel.Kind, rel.Reason = notes.Kind, notes.Reason
		}
	}
	if in.VideoCodec != "" {
		rel.Codec = cmp.Or(videoWord(upstream.Parse(in.VideoCodec, grammar(r.film)).Codec), rel.Codec)
	}
	labels := Labelled(in.Group, in.Tracker)
	rel.Group, rel.Tracker, rel.TrackerType, rel.DualAudio = labels.Group, labels.Tracker, labels.TrackerType, in.DualAudio
	return rel
}

// Title is what a release title states, read as one string: a '/' in it
// ("Fate/Zero") is no folder's.
func Title(title string, film bool) Release {
	one := read(title, film)
	rel := stated([]reading{one})
	rel.Revision = one.revision
	return rel
}
