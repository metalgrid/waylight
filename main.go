// Command waylight runs an isolated preview or an explicit greetd client.
package main

import (
	"context"
	"embed"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/metalgrid/weld"
	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

//go:embed assets
var assets embed.FS

var demoSessions = []string{"Hyprland", "Hyprland (uwsm-managed)", "Weston"}
var actions = []string{"Sleep", "Restart", "Shut Down"}

const warning = "Preview only. Use sample text, never real credentials."

const (
	idle    = "idle"
	secret  = "secret"
	waiting = "waiting"
	result  = "result"
)

type tile struct {
	id              ui.ID
	label, username string
	picture         ui.Image
}

type greeter struct {
	window                 *weld.Window
	theme                  *widget.FileTheme
	live                   *backend // nil in the isolated preview
	name, password, answer *widget.TextState
	session                *widget.DropdownState
	sessionNames           []string
	tiles                  []tile
	selected               int
	phase                  string
	fail, light            bool
	message, confirm       string
	attempt                int
	controls               []ui.Element
	boxes                  map[ui.ID]ui.Rect
	images                 map[string]ui.Image
	wallpaper              ui.Image
	captions               []ui.PaintCommand
	size                   ui.Size
	panel                  ui.Rect
	firstFrame             bool
	notice                 *widget.Paragraph
	scroll                 *widget.ScrollView
	noticeText             string
}

func init() { runtime.LockOSThread() }

func main() {
	o, err := parseOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if o.help {
		fmt.Println(usage)
		return
	}
	if o.browser {
		os.Exit(runBrowser())
	}
	os.Exit(run(o))
}

func run(o options) int {
	o = themeOptions(o)
	title := "Waylight — Weld preview"
	var live *backend
	if o.real {
		title = "Waylight — Sign in"
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		live = discover(ctx, o)
		if ctx.Err() != nil {
			live.shutdown()
			return 1
		}
	}
	err := weld.Run(weld.Options{Title: title, Width: 1100, Height: 720}, func(w *weld.Window) (ui.Element, error) {
		p, err := newGreeter(w, live, o)
		if err != nil {
			return nil, err
		}
		if err := p.bind(); err != nil {
			return nil, err
		}
		if live != nil {
			live.start(p)
		} else {
			p.focusIdentity()
		}
		p.tick()
		return p, nil
	})
	if err != nil {
		log.Print(err)
	}
	if live != nil {
		if live.shutdown() {
			return 0
		}
		return 1
	}
	if err != nil {
		return 1
	}
	return 0
}

func (p *greeter) bind() error {
	for _, id := range []ui.ID{"username", "password", "answer"} {
		if err := p.window.ShortcutsFor(id).BindShortcut("Enter", p.submit); err != nil {
			return err
		}
	}
	for i, t := range p.tiles {
		keys := p.window.ShortcutsFor(t.id)
		for key, index := range map[string]int{
			"ArrowLeft": max(i-1, 0), "ArrowRight": min(i+1, len(p.tiles)-1),
			"Home": 0, "End": len(p.tiles) - 1,
		} {
			if err := keys.BindShortcut(key, func() { p.focus(p.tiles[index].id) }); err != nil {
				return err
			}
		}
		if err := keys.BindShortcut("Space", func() { p.choose(i) }); err != nil {
			return err
		}
	}
	return p.window.Shortcuts().BindShortcut("Escape", p.cancel)
}

func (p *greeter) tick() {
	time.AfterFunc(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)), func() {
		// A closed window discards the callback and stops the clock.
		p.window.Post(func() error { p.tick(); return nil })
	})
}

func newGreeter(w *weld.Window, live *backend, o options) (*greeter, error) {
	images := make(map[string]ui.Image)
	entries, err := assets.ReadDir("assets")
	if err != nil {
		return nil, err
	}
	for _, file := range entries {
		if live != nil && strings.HasPrefix(file.Name(), "demo-") {
			continue
		}
		img, err := ui.LoadImageFS(assets, "assets/"+file.Name())
		if err != nil {
			return nil, err
		}
		images[strings.TrimSuffix(file.Name(), ".png")] = img
	}
	return greeterWithImages(w, live, o, images)
}

// Theme samples share the browser's immutable artwork.
func greeterWithImages(w *weld.Window, live *backend, o options, images map[string]ui.Image) (*greeter, error) {
	p := &greeter{
		window: w, live: live,
		name: widget.NewTextState(), password: widget.NewTextState(), answer: widget.NewTextState(),
		session: widget.NewDropdownState(), images: images,
	}
	p.session.Select(0)
	if live == nil {
		p.phase = idle
		p.message = warning
		p.sessionNames = demoSessions
		for _, label := range []string{"Alex", "Sam", "Lee", "Robin", "Jules"} {
			user := "demo-" + strings.ToLower(label)
			p.tiles = append(p.tiles, tile{id: ui.ID(label), label: label, username: user, picture: p.images[user]})
		}
		p.name.SetText(p.tiles[0].username)
	} else {
		live.restore(p)
	}
	p.tiles = append(p.tiles, tile{id: "other-user", label: "Other user"})
	style := widget.DefaultStyle()
	p.controls = append(p.controls, widget.NewDropdown("session", p.sessionNames, p.session, style, nil))
	button := func(id ui.ID, label string, action func()) {
		b := widget.NewButton(id, label, style, action)
		b.SetAccessibleName(label)
		p.controls = append(p.controls, b)
	}
	button("theme", "Switch theme", p.switchTheme)
	if live != nil {
		button("exit", "Exit", func() {
			if p.phase == "disconnected" {
				w.Close()
			}
		})
	}
	// Register the same CSS targets in preview and real mode.
	noticeStyle := widget.DefaultStyle()
	noticeStyle.FontSize = 14
	noticeStyle.Padding = 4
	p.notice = widget.NewParagraph("notice-text", "", noticeStyle)
	p.scroll = widget.NewScrollView("notice", p.notice, noticeStyle)
	p.controls = append(p.controls, p.scroll)
	for i, t := range p.tiles {
		label := t.label
		if t.username != "" {
			label += " (" + t.username + ")"
		}
		button(t.id, label, func() { p.choose(i) })
	}
	name := widget.NewInputBox("username", p.name, style, p.nameChanged)
	name.SetPlaceholder("Username")
	name.SetAccessibleName("Username")
	password := widget.NewPasswordBox("password", p.password, style, nil)
	hint := "Sample password"
	if live != nil {
		hint = "Enter answer"
	}
	password.SetPlaceholder(hint)
	password.SetAccessibleName(hint)
	answer := widget.NewInputBox("answer", p.answer, style, nil)
	answer.SetPlaceholder("Enter answer")
	answer.SetAccessibleName("Visible answer")
	p.controls = append(p.controls, name, password, answer)
	button("submit", "Sign in", p.submit)
	if live != nil {
		button("face", "Sign in with face recognition", func() { p.begin(true) })
	}
	button("cancel", "Cancel", p.cancel)
	button("continue", "Continue", func() {
		if live == nil {
			p.cancel()
		} else {
			p.submit()
		}
	})
	if live == nil {
		button("outcome", "Change simulated result", func() { p.fail = !p.fail })
	}
	for i, action := range actions {
		button(ui.ID(action), action, func() { p.requestPower(i) })
	}
	button("no", "No", p.cancel)
	button("yes", "Yes", func() { p.power(p.confirm) })
	if err := p.loadTheme(o); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *greeter) focus(id ui.ID) {
	if p.window != nil {
		if err := p.window.RequestFocus(id); err != nil {
			log.Print(err)
		}
	}
}

func (p *greeter) manual() bool { return p.selected == len(p.tiles)-1 }

func (p *greeter) focusIdentity() {
	if p.manual() {
		p.focus("username")
	} else {
		p.focus("submit")
	}
}

func (p *greeter) clearAnswer() { p.password.SetText(""); p.answer.SetText("") }

func (p *greeter) choose(i int) {
	if p.confirm != "" || !p.interactive() {
		return
	}
	p.session.SetOpen(false)
	if p.live != nil && p.phase != idle {
		// PAM can count a cancelled password prompt as a failed login.
		if i == p.selected && p.phase != "cancelling" {
			return
		}
		p.deferIntent(func() { p.choose(i) })
		return
	}
	p.attempt++
	p.clearAnswer()
	p.selected = i
	p.phase = idle
	p.message = ""
	if p.live == nil {
		p.message = warning
	}
	p.name.SetText(p.tiles[i].username)
	p.focusIdentity()
}

func (p *greeter) submit() {
	if p.confirm != "" {
		return
	}
	if p.live != nil {
		if p.phase == idle {
			p.begin(false)
		} else {
			p.respond()
		}
		return
	}
	switch p.phase {
	case idle:
		if strings.TrimSpace(p.name.Text()) == "" {
			p.message = "Enter a sample username."
			p.focus("username")
			return
		}
		p.session.SetOpen(false)
		p.phase = secret
		p.message = "No authentication request will be sent."
		p.focus("password")
	case secret:
		// The preview result never depends on the input.
		p.clearAnswer()
		p.phase = waiting
		p.message = "Simulating sign-in…"
		p.focus("cancel")
		p.attempt++
		attempt := p.attempt
		if p.window != nil {
			time.AfterFunc(850*time.Millisecond, func() { p.window.Post(func() error { p.finish(attempt); return nil }) })
		}
	}
}

func (p *greeter) finish(attempt int) {
	if p.live != nil || p.phase != waiting || p.attempt != attempt {
		return
	}
	p.phase = result
	p.message = fmt.Sprintf("Preview complete · %s · Nothing was sent or saved.", p.sessionNames[p.session.Selected()])
	if p.fail {
		p.message = "Sign-in failed (simulation). No credentials were checked."
	}
	p.focus("continue")
}

func (p *greeter) cancel() {
	if p.session.Open() {
		p.session.SetOpen(false)
		return
	}
	if p.confirm != "" {
		p.confirm = ""
		p.focusIdentity()
		return
	}
	if p.live != nil {
		p.deferIntent(nil)
		return
	}
	if p.phase != idle {
		p.message = "Preview cancelled."
		if p.phase == result {
			p.message = warning
		}
		p.phase = idle
	}
	p.attempt++
	p.clearAnswer()
	p.focusIdentity()
}

func (p *greeter) requestPower(i int) {
	if !p.canPower(i) || p.confirm != "" {
		return
	}
	p.session.SetOpen(false)
	if p.live != nil && p.phase != idle {
		p.deferIntent(func() { p.requestPower(i) })
		return
	}
	p.clearAnswer()
	p.attempt++
	p.phase = idle
	if i == 0 {
		p.power(actions[i])
		return
	}
	p.confirm = actions[i]
	p.focus("no")
}

func (p *greeter) power(action string) {
	if p.live != nil {
		p.runPower(action)
		return
	}
	p.cancel()
	p.message = action + " simulated. No system changes."
}
