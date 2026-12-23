package ui

import (
	"fmt"
	"image"
	"strings"

	"github.com/diggyen/SimpleClient/internal/domain"
	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/inputdev"
	"github.com/diggyen/SimpleClient/internal/rdp"
	"github.com/diggyen/SimpleClient/internal/version"
)

const (
	padding = 8 // general padding

	gitURL = "github.com/diggyen/SimpleClient"

	// Separator between the project and the build on the footer line. Go Mono
	// covers U+00B7; TestDrawText_FooterSeparatorRenders keeps it honest.
	buildSep = "  \u00b7  "
)

// Discovery card metrics. The card is centred rather than stretched edge to
// edge: a full-width list on a 1280px screen puts the hostname and its latency
// so far apart that they stop reading as one row.
const (
	// Two widths, because the list has two shapes. With reverse DNS the rows
	// carry a name and an address; without it — the common case on a flat
	// office network — the name column holds the IP and the address column is
	// empty, and a card sized for both columns is mostly whitespace around
	// fifteen characters of text.
	cardMaxW    = 700
	cardNarrowW = 470
	cardMinW    = 400
	cardMaxH    = 620
	cardMargin  = 48 // minimum gap between the card and the screen edge
	cardHeader  = 44
	cardColumns = 22 // the column-heading strip between the header and the rows
	cardFooter  = 56
	cardRowH    = 28
	cardPad     = 18
	cardMinRows = 4 // keeps the card from collapsing around one or two hosts
	scrollBarW  = 4
	logoTop     = 44 // top of the header block
	logoGap     = 40 // between the header block and the card
	logoGapLow  = 16 // the same on a screen under 600 lines
	hintsBottom = 52 // distance from the bottom of the screen to the key hints
	bannerGap   = 14 // between the card and the message banner under it
	bannerH     = 32 // a one-line banner
)

// Column geometry, in character cells from the left edge of the list.
const (
	colNameChars    = 18 // name column: a short hostname, or an IPv4 address
	latencyNumChars = 7  // "9999 ms" — a fixed column, so the bars stay aligned
	meterGap        = 9  // between the signal bars and the number
)

// discoveryLayout is the single source of truth for where the discovery screen
// puts things. Rendering and mouse hit-testing both derive from it, so a click
// cannot land on a row the renderer drew somewhere else.
type discoveryLayout struct {
	Screen  image.Rectangle
	Logo    logoLayout
	Card    image.Rectangle
	Header  image.Rectangle
	Columns image.Rectangle
	List    image.Rectangle
	Footer  image.Rectangle
	RowH    int
	Rows    int  // how many rows fit in List
	Address bool // whether the address column is drawn, and paid for in width
}

// layoutDiscovery returns the card at its full height. Run uses it to size the
// scrolling window, which must stay fixed even as the card grows during a scan.
func layoutDiscovery(screen image.Rectangle) discoveryLayout {
	return layoutDiscoveryRows(screen, 1<<30, true)
}

// layoutDiscoveryFor sizes the card to the number of hosts on offer, so a short
// list does not sit in a mostly empty panel. Once the list is longer than the
// screen allows this is identical to layoutDiscovery, which is why the scroll
// arithmetic stays consistent.
func layoutDiscoveryFor(screen image.Rectangle, hosts []domain.Host) discoveryLayout {
	return layoutDiscoveryRows(screen, len(hosts), anyHostname(hosts))
}

// anyHostname reports whether any host resolved to a name. If none did, the
// address column would repeat what the name column already shows.
func anyHostname(hosts []domain.Host) bool {
	for _, h := range hosts {
		if h.Hostname != "" {
			return true
		}
	}
	return false
}

func layoutDiscoveryRows(screen image.Rectangle, rows int, address bool) discoveryLayout {
	w, h := screen.Dx(), screen.Dy()

	maxW := cardNarrowW
	if address {
		maxW = cardMaxW
	}
	cardW := clampInt(w-2*cardMargin, cardMinW, maxW)

	// The band the wordmark and the card share, above the pinned key hints and
	// the banner under the card. A list long enough to fill the screen without
	// that room left the banner nowhere to go but over the key hints.
	regionTop := logoTop
	regionBottom := h - hintsBottom - CharH - 20 - bannerGap - bannerH
	logoH := logoHeight(w, h)
	gap := logoGap
	if h < 600 {
		gap = logoGapLow
	}

	avail := regionBottom - regionTop - logoH - gap
	if avail > cardMaxH {
		avail = cardMaxH
	}

	fixed := cardHeader + cardColumns + cardFooter + cardPad
	maxRows := (avail - fixed) / cardRowH
	if maxRows < 1 {
		maxRows = 1
	}
	rows = clampInt(rows, cardMinRows, maxRows)

	cardH := fixed + rows*cardRowH

	// The wordmark and the card are centred as one stack, not placed
	// independently. Pinning the wordmark to the top and centring the card in
	// what was left over opened a gap between them that grew with the screen,
	// until the two read as unrelated objects rather than as one page.
	stackH := logoH + gap + cardH
	stackTop := regionTop + (regionBottom-regionTop-stackH)/2
	if stackTop < regionTop {
		stackTop = regionTop
	}

	logo := layoutLogo(w, h, stackTop)
	card := image.Rect(0, 0, cardW, cardH).
		Add(image.Pt((w-cardW)/2, logo.Bounds.Max.Y+gap))

	l := discoveryLayout{
		Screen:  screen,
		Logo:    logo,
		Card:    card,
		Header:  image.Rect(card.Min.X, card.Min.Y, card.Max.X, card.Min.Y+cardHeader),
		Footer:  image.Rect(card.Min.X, card.Max.Y-cardFooter, card.Max.X, card.Max.Y),
		RowH:    cardRowH,
		Rows:    rows,
		Address: address,
	}
	l.Columns = image.Rect(card.Min.X+1, l.Header.Max.Y, card.Max.X-1, l.Header.Max.Y+cardColumns)
	l.List = image.Rect(
		card.Min.X+1, l.Columns.Max.Y+cardPad/2,
		card.Max.X-1, l.Columns.Max.Y+cardPad/2+rows*cardRowH,
	)
	return l
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	return v
}

// rowRect returns the screen rectangle of the i'th visible row.
func (l discoveryLayout) rowRect(i int) image.Rectangle {
	y := l.List.Min.Y + i*l.RowH
	return image.Rect(l.List.Min.X, y, l.List.Max.X, y+l.RowH)
}

// rowAt maps a screen coordinate to a visible row index, or -1.
func (l discoveryLayout) rowAt(x, y int) int {
	if !image.Pt(x, y).In(l.List) {
		return -1
	}
	i := (y - l.List.Min.Y) / l.RowH
	if i < 0 || i >= l.Rows {
		return -1
	}
	return i
}

// renderDiscovery draws the main host-discovery screen.
func renderDiscovery(img *image.RGBA, state *UIState) {
	l := layoutDiscoveryFor(img.Bounds(), state.Hosts)

	FillRect(img, l.Screen, ColorBG)

	drawLogo(img, l.Logo)
	drawBadges(img, state)

	DrawPanel(img, l.Card, ColorPanel, ColorBorder)

	renderCardHeader(img, l, state)
	renderColumnHeadings(img, l, state)

	visible := state.VisibleHosts(l.Rows)
	if len(visible) == 0 {
		renderEmptyList(img, l, state)
	} else {
		renderHostRows(img, l, state, visible)
	}

	renderCardFooter(img, l, state)
	renderErrorBanner(img, l, state)
	renderUpdateBanner(img, l, state)
	renderKeyHints(img, l, state)
}

// What a badge of the server list is.
const (
	badgeNone = iota
	badgeAddr
	badgeSound
	badgeKeyboard
	badgeLanguage
)

type badge struct {
	kind int
	text string
}

// badges are the caps in the top-right corner: the kiosk's address, sound
// output, layout, then language; F3 and F2 change the last two, in the order
// they sit in the footer.
func badges(state *UIState) []badge {
	addr := i18n.T(i18n.BadgeNoAddr)
	if state.Addr != "" {
		how := "DHCP"
		if state.AddrStatic {
			how = i18n.T(i18n.BadgeStatic)
		}
		addr = state.Addr + " " + how
	}
	out := []badge{{badgeAddr, "IP: " + addr}}
	// Where sound goes, when there is any sound hardware.
	if rdp.Audio != nil {
		if d, ok := rdp.Audio.Sel.Output(); ok {
			out = append(out, badge{badgeSound, i18n.T(i18n.BadgeSound) + ": " + d.Label()})
		}
	}
	return append(out,
		badge{badgeKeyboard, i18n.T(i18n.BadgeKeyboard) + ": " + inputdev.CurrentLayout().Label()},
		badge{badgeLanguage, i18n.T(i18n.BadgeLanguage) + ": " + strings.ToUpper(string(i18n.Current()))},
	)
}

// placeBadges is where each of them goes.
func placeBadges(screen image.Rectangle, all []badge) []image.Rectangle {
	total := (len(all) - 1) * 6
	for _, b := range all {
		total += TextWidth(b.text, false) + 10
	}
	x := screen.Max.X - padding*3 - total
	var at []image.Rectangle
	for _, b := range all {
		w := TextWidth(b.text, false) + 10
		at = append(at, image.Rect(x, padding*2, x+w, padding*2+CharH+8))
		x += w + 6
	}
	return at
}

// badgeAt is which badge is at p.
func badgeAt(screen image.Rectangle, state *UIState, p image.Point) int {
	all := badges(state)
	for i, r := range placeBadges(screen, all) {
		if p.In(r) {
			return all[i].kind
		}
	}
	return badgeNone
}

func drawBadges(img *image.RGBA, state *UIState) {
	all := badges(state)
	for i, r := range placeBadges(img.Bounds(), all) {
		DrawKeycap(img, r.Min.X, r.Min.Y, all[i].text)
	}
}

// renderCardHeader draws the card's title strip.
func renderCardHeader(img *image.RGBA, l discoveryLayout, state *UIState) {
	strip := image.Rect(l.Header.Min.X+1, l.Header.Min.Y+1, l.Header.Max.X-1, l.Header.Max.Y)
	FillNotchedTop(img, strip, ColorCardHeader)
	// Restore the panel's lit top edge, which the strip has just painted over.
	DrawHLine(img, strip.Min.X+2, strip.Max.X-2, strip.Min.Y, ColorPanelEdge)
	DrawHLine(img, strip.Min.X, strip.Max.X, strip.Max.Y-1, ColorBorder)

	textY := l.Header.Min.Y + (cardHeader-CharH)/2

	// A short accent tick ahead of the title. It ties the card to the mark and
	// gives the title a left edge to sit against.
	FillRect(img, image.Rect(
		l.Header.Min.X+cardPad, textY+1,
		l.Header.Min.X+cardPad+3, textY+CharH-1,
	), ColorAccent)

	DrawText(img, l.Header.Min.X+cardPad+11, textY, i18n.T(i18n.SelectServer), ColorText)

	count := i18n.HostCount(len(state.Hosts))
	DrawText(img, l.Header.Max.X-cardPad-TextWidth(count, false), textY, count, ColorDim)
}

// renderColumnHeadings labels the three columns the rows are set in.
func renderColumnHeadings(img *image.RGBA, l discoveryLayout, state *UIState) {
	y := l.Columns.Min.Y + (cardColumns-CharH)/2 + 1
	const tracking = 1

	DrawTextTracked(img, l.List.Min.X+cardPad+11, y, i18n.T(i18n.ColumnServer), tracking, ColorDim)
	if l.Address {
		DrawTextTracked(img, l.List.Min.X+cardPad+11+colNameChars*CharW, y,
			i18n.T(i18n.ColumnAddress), tracking, ColorDim)
	}

	latency := i18n.T(i18n.ColumnLatency)
	DrawTextTracked(img, l.rightEdge(state)-TrackedWidth(latency, tracking), y,
		latency, tracking, ColorDim)

	DrawHLine(img, l.Columns.Min.X+cardPad, l.Columns.Max.X-cardPad, l.Columns.Max.Y-1, ColorBorder)
}

// rightEdge is where the latency column ends, kept clear of the scrollbar when
// the list has one.
func (l discoveryLayout) rightEdge(state *UIState) int {
	edge := l.List.Max.X - cardPad
	if len(state.Hosts) > l.Rows {
		edge -= scrollBarW + 6
	}
	return edge
}

// renderHostRows draws the visible slice of the host list.
func renderHostRows(img *image.RGBA, l discoveryLayout, state *UIState, visible []domain.Host) {
	markerX := l.List.Min.X + cardPad
	nameX := markerX + 11
	ipX := nameX + colNameChars*CharW
	rightEdge := l.rightEdge(state)

	for i, host := range visible {
		absIdx := state.ScrollOffset + i
		row := l.rowRect(i)
		selected := absIdx == state.SelectedIdx

		switch {
		case selected:
			FillRect(img, row, ColorSelected)
			// An accent bar on the leading edge marks the selection more
			// clearly than a border on a low-contrast display.
			FillRect(img, image.Rect(row.Min.X, row.Min.Y, row.Min.X+3, row.Max.Y), ColorAccent)
		case absIdx%2 == 1:
			// Band by absolute index so the stripes do not flip as the list
			// scrolls under the selection.
			FillRect(img, row, ColorRowHover)
		}

		textY := row.Min.Y + (l.RowH-CharH)/2

		nameColor, ipColor := ColorMuted, ColorDim
		if selected {
			nameColor, ipColor = ColorText, ColorMuted
			DrawChevron(img, markerX+1, textY+3, ColorAccent)
		}

		DrawText(img, nameX, textY, host.DisplayName(), nameColor)

		// The IP is redundant when it is already the display name, and the
		// column is not there at all when no host has a name.
		if l.Address && host.Hostname != "" && ipX+TextWidth(host.IP.String(), false) < rightEdge-90 {
			DrawText(img, ipX, textY, host.IP.String(), ipColor)
		}

		if host.LatencyMs > 0 {
			drawLatency(img, rightEdge, textY, host.LatencyMs)
		}
	}

	drawScrollBar(img, l, len(state.Hosts), state.ScrollOffset)
}

// drawLatency renders one host's round-trip time as a number with a signal
// staircase beside it, right-aligned to edge. The bars make the column
// comparable at a glance; the number is for when the difference matters.
func drawLatency(img *image.RGBA, edge, textY int, ms int64) {
	c := LatencyColor(ms)

	// The number is right-aligned inside a fixed column instead of against the
	// card edge, so the staircases line up down the list rather than stepping
	// left and right with the width of each number.
	label := fmt.Sprintf("%d ms", ms)
	DrawText(img, edge-TextWidth(label, false), textY, label, c)

	sigX := edge - latencyNumChars*CharW - meterGap - SignalWidth
	DrawSignal(img, image.Rect(sigX, textY+1, sigX+SignalWidth, textY+CharH-1),
		latencyStrength(ms), c)
}

// latencyStrength grades a round-trip time onto the signal staircase, on the
// same thresholds LatencyColor uses so the bars and the colour never disagree.
func latencyStrength(ms int64) int {
	switch {
	case ms <= 0:
		return 0
	case ms < 20:
		return 4
	case ms < 50:
		return 3
	case ms < 150:
		return 2
	default:
		return 1
	}
}

// renderEmptyList draws the placeholder shown before anything is found.
func renderEmptyList(img *image.RGBA, l discoveryLayout, state *UIState) {
	cx := l.List.Min.X + l.List.Dx()/2
	cy := l.List.Min.Y + l.List.Dy()/2

	if !state.ScanDone {
		const cell = 9
		DrawSpinner(img, cx-SpinnerSize(cell)/2, cy-SpinnerSize(cell)-4,
			state.SpinnerTick, cell, ColorAccent)

		msg := i18n.T(i18n.Scanning)
		DrawText(img, cx-TextWidth(msg, false)/2, cy+8, msg, ColorMuted)
		return
	}

	if msg := strings.ToUpper(i18n.T(i18n.NoServersFound)); PixelTextCovers(msg) {
		DrawPixelText(img, cx-PixelTextWidth(msg, 2)/2, cy-2*CharH, msg, 2, ColorMuted)
	} else {
		msg := i18n.T(i18n.NoServersFound)
		DrawTextLarge(img, cx-TextWidth(msg, true)/2, cy-2*CharH, msg, ColorMuted)
	}

	// Wrap the explanation so it never runs past the card.
	subnet := state.Subnet
	if subnet == "" {
		subnet = "?"
	}
	port := state.ScanPort
	if port == 0 {
		port = domain.DefaultRDPPort
	}
	hint := fmt.Sprintf(i18n.T(i18n.NoServersHint), subnet, port)
	maxChars := (l.List.Dx() - 2*cardPad) / CharW
	for n, line := range wrapText(hint, maxChars) {
		DrawText(img, cx-TextWidth(line, false)/2, cy+12+n*(CharH+4), line, ColorDim)
	}
}

// renderCardFooter draws the scan status and its progress meter.
func renderCardFooter(img *image.RGBA, l discoveryLayout, state *UIState) {
	DrawHLine(img, l.Footer.Min.X+1, l.Footer.Max.X-1, l.Footer.Min.Y, ColorBorder)

	status := i18n.T(i18n.Scanning)
	statusColor := ColorMuted
	if state.ScanDone {
		status = i18n.T(i18n.ScanComplete)
		statusColor = ColorSuccess
	}

	// A state dot ahead of the label: on a card this dense the colour of a word
	// is easy to miss, a filled square next to it is not.
	dotY := l.Footer.Min.Y + 15
	FillRect(img, image.Rect(l.Footer.Min.X+cardPad, dotY, l.Footer.Min.X+cardPad+6, dotY+6), statusColor)
	DrawText(img, l.Footer.Min.X+cardPad+14, l.Footer.Min.Y+12, status, statusColor)

	pct := fmt.Sprintf("%d%%", int(state.ScanProgress*100))
	DrawText(img, l.Footer.Max.X-cardPad-TextWidth(pct, false), l.Footer.Min.Y+12, pct, ColorDim)

	bar := image.Rect(
		l.Footer.Min.X+cardPad, l.Footer.Min.Y+34,
		l.Footer.Max.X-cardPad, l.Footer.Min.Y+40,
	)
	DrawProgressBar(img, bar, state.ScanProgress, ColorAccent, ColorTrack)
}

// errorBanner is where the transient message strip goes: under the card, in the
// room layoutDiscoveryRows keeps for it.
func (l discoveryLayout) errorBanner() image.Rectangle {
	return image.Rect(l.Card.Min.X, l.Card.Max.Y+bannerGap, l.Card.Max.X, l.Card.Max.Y+bannerGap+bannerH)
}

// renderErrorBanner draws the transient message strip under the card.
func renderErrorBanner(img *image.RGBA, l discoveryLayout, state *UIState) {
	if state.ErrorMsg == "" {
		return
	}
	banner := l.errorBanner()
	FillNotched(img, banner, ColorErrorBorder)
	FillNotched(img, banner.Inset(1), ColorErrorBG)

	textY := banner.Min.Y + (banner.Dy()-CharH)/2

	// The leading bar gives the banner the same anatomy as a selected row.
	FillRect(img, image.Rect(banner.Min.X+2, banner.Min.Y+2, banner.Min.X+5, banner.Max.Y-2), ColorError)
	FillRect(img, image.Rect(banner.Min.X+cardPad, textY+1, banner.Min.X+cardPad+5, textY+6), ColorError)
	DrawText(img, banner.Min.X+cardPad+13, textY, state.ErrorMsg, ColorText)
}

// keyHints pairs each key with the action it performs, so the footer can set
// the key as a cap and the action as plain text. f9 is what F9 does, if
// anything: install to disk, from a USB stick or CD, or update a disk install.
func keyHints(f9 string) [][2]string {
	h := [][2]string{
		{"↑↓", i18n.T(i18n.HintSelect)},
		{"Enter", i18n.T(i18n.HintConnect)},
		{"F7", i18n.T(i18n.HintAddress)},
		{"F8", i18n.T(i18n.HintNetwork)},
		{"F5", i18n.T(i18n.HintRefresh)},
		{"F2", i18n.T(i18n.HintLanguage)},
		{"F3", i18n.T(i18n.HintKeyboard)},
		{"F11", i18n.T(i18n.HintDisplay)},
		{"F4", i18n.T(i18n.HintPower)},
	}
	if f9 != "" {
		h = append(h, [2]string{"F9", f9})
	}
	return h
}

// f9Hint is what F9 does on this kiosk.
func f9Hint(state *UIState) string {
	switch {
	case state.CanInstall:
		return i18n.T(i18n.HintInstall)
	case state.Boot.Installed():
		return i18n.T(i18n.HintUpdate)
	}
	return ""
}

// fitKeyHints drops hints until the row fits in width, the ones before F4
// and F9 first: on a narrow screen, installing is what the person at a fresh
// kiosk is most likely to be looking for, the way to switch it off is not to
// be hidden, and the other keys still work unlabelled.
func fitKeyHints(hints [][2]string, width int) [][2]string {
	for len(hints) > 3 && keyHintsWidth(hints) > width {
		drop := len(hints) - 1
		for drop > 0 && keptHint(hints[drop][0]) {
			drop--
		}
		hints = append(hints[:drop:drop], hints[drop+1:]...)
	}
	return hints
}

// keptHint reports whether a narrow screen keeps the hint for key.
func keptHint(key string) bool {
	return key == "F4" || key == "F9" || key == "F11"
}

// keyHintsWidth measures a hint row so it can be centred.
func keyHintsWidth(hints [][2]string) int {
	const capGap, pairGap = 7, 22
	w := 0
	for i, h := range hints {
		if i > 0 {
			w += pairGap
		}
		w += TextWidth(h[0], false) + 10 + capGap + TextWidth(h[1], false)
	}
	return w
}

// placeKeyHints lays the key legend out on screen: each hint with the
// rectangle it covers, its key's cap and its label. Drawing and the mouse
// share it.
func placeKeyHints(screen image.Rectangle, state *UIState) (hints [][2]string, at []image.Rectangle) {
	const capGap, pairGap = 7, 22

	hints = fitKeyHints(keyHints(f9Hint(state)), screen.Dx()-2*padding)
	y := screen.Max.Y - hintsBottom
	x := screen.Min.X + (screen.Dx()-keyHintsWidth(hints))/2
	for _, h := range hints {
		w := TextWidth(h[0], false) + 10 + capGap + TextWidth(h[1], false)
		at = append(at, image.Rect(x, y, x+w, y+CharH+8))
		x += w + pairGap
	}
	return hints, at
}

// keyHintAt is the key of the hint at p, or "" where there is none.
func keyHintAt(screen image.Rectangle, state *UIState, p image.Point) string {
	hints, at := placeKeyHints(screen, state)
	for i, r := range at {
		if p.In(r) {
			return hints[i][0]
		}
	}
	return ""
}

// renderKeyHints draws the bottom key legend and the project URL.
func renderKeyHints(img *image.RGBA, l discoveryLayout, state *UIState) {
	const capGap = 7

	hints, at := placeKeyHints(l.Screen, state)
	for i, h := range hints {
		x := at[i].Min.X + DrawKeycap(img, at[i].Min.X, at[i].Min.Y, h[0]) + capGap
		DrawText(img, x, at[i].Min.Y+4, h[1], ColorDim)
	}

	// Project and build, on one centred line. The version is a shade brighter
	// than the URL: it is the one thing on this screen someone reporting a fault
	// has to be able to read back, and the kiosk offers no other way to ask.
	// What decodes the sessions' video goes with it, the GPU or the CPU, once
	// the engine has found out, and on a disk install a newer release, once a
	// check has found one.
	ver := version.Version
	if gpu, known := rdp.Decoder(); known {
		if gpu == "" {
			gpu = i18n.T(i18n.VideoCPU)
			// Why, when it is safe graphics: no GPU runs at all then, and
			// the person reading this back needs to say so.
			if state.SafeGfx {
				gpu += " (" + i18n.T(i18n.VideoSafe) + ")"
			}
		}
		ver += buildSep + i18n.T(i18n.BadgeVideo) + ": " + gpu
	}
	note := updateNote(&state.Update)
	if note != "" {
		note = buildSep + note
	}
	// The URL goes first when the line is wider than a narrow screen: the
	// version and what follows it are what someone reports a fault with.
	url := gitURL + buildSep
	if TextWidth(url+ver+note, false) > l.Screen.Dx()-2*padding {
		url = ""
	}
	x := l.Screen.Min.X + (l.Screen.Dx()-TextWidth(url+ver+note, false))/2
	urlY := l.Screen.Max.Y - hintsBottom + CharH + 18

	DrawText(img, x, urlY, url, ColorFaint)
	x += TextWidth(url, false)
	DrawText(img, x, urlY, ver, ColorDim)
	x += TextWidth(ver, false)
	DrawText(img, x, urlY, note, ColorSuccess)
}

// drawScrollBar shows the visible portion of a list too long for the card.
func drawScrollBar(img *image.RGBA, l discoveryLayout, total, offset int) {
	if total <= l.Rows || l.Rows == 0 {
		return
	}

	track := image.Rect(l.List.Max.X-scrollBarW-2, l.List.Min.Y, l.List.Max.X-2, l.List.Max.Y)
	FillRect(img, track, ColorTrack)

	thumbH := track.Dy() * l.Rows / total
	if thumbH < 16 {
		thumbH = 16
	}
	maxOffset := total - l.Rows
	thumbY := track.Min.Y
	if maxOffset > 0 {
		thumbY += (track.Dy() - thumbH) * offset / maxOffset
	}
	FillRect(img, image.Rect(track.Min.X, thumbY, track.Max.X, thumbY+thumbH), ColorScrollBar)
}

// wrapText breaks s into lines of at most width characters, on word boundaries.
func wrapText(s string, width int) []string {
	if width <= 0 {
		return nil
	}
	var (
		lines []string
		line  string
	)
	for _, word := range strings.Fields(s) {
		switch {
		case line == "":
			line = word
		case len([]rune(line))+1+len([]rune(word)) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
