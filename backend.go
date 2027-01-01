package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/metalgrid/weld"
	"github.com/metalgrid/weld/ui"

	"github.com/metalgrid/waylight/internal/accounts"
	"github.com/metalgrid/waylight/internal/desktop"
	"github.com/metalgrid/waylight/internal/login"
	"github.com/metalgrid/waylight/internal/sessions"
	"github.com/metalgrid/waylight/internal/state"
)

// Only the window thread changes the presentation and pending intention.
// The socket worker owns the entire greetd conversation, including cleanup.
type backend struct {
	ctx                context.Context
	stop               context.CancelFunc
	workers            sync.WaitGroup
	options            options
	desktops           []sessions.Session
	users              []accounts.Account
	savedID, savedUser string
	commands           chan login.Command
	launched           bool // Read only after workers.Wait.
	face               *desktop.Face
	enrollment         desktop.FaceEvent
	capabilities       uint32
	token              uint64
	secretSubmitted    bool
	prompt             string
	pending            func()
	checkTimer         *time.Timer
}

func discover(parent context.Context, o options) *backend {
	ctx, cancel := context.WithCancel(parent)
	b := &backend{ctx: ctx, stop: cancel, options: o, commands: make(chan login.Command, 16), face: desktop.NewFace()}
	// Freeze desktop and tile identities before Weld registers the input tree.
	users := make(chan []accounts.Account, 1)
	go func() { users <- accounts.Discover(ctx) }()
	b.desktops = sessions.Discover()
	if o.stateDir != "" {
		b.savedID, b.savedUser = state.Load(o.stateDir)
	}
	b.users = <-users
	b.users = b.users[:min(5, len(b.users))]
	return b
}

func portrait(data []byte) ui.Image {
	if len(data) == 0 {
		return ui.Image{}
	}
	// AccountsService pictures have already passed the size and format checks.
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return ui.Image{}
	}
	n := min(src.Bounds().Dx(), src.Bounds().Dy())
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	origin := image.Pt((src.Bounds().Dx()-n)/2, (src.Bounds().Dy()-n)/2)
	draw.DrawMask(img, img.Bounds(), src, origin, &image.Alpha{Pix: circle(n), Stride: n, Rect: img.Bounds()}, image.Point{}, draw.Src)
	pic, err := ui.NewImage(img)
	if err != nil {
		return ui.Image{}
	}
	return pic
}

func circle(n int) []byte {
	mask := make([]byte, n*n)
	for y := range n {
		for x := range n {
			dx, dy := 2*x+1-n, 2*y+1-n
			if dx*dx+dy*dy <= n*n {
				mask[y*n+x] = 255
			}
		}
	}
	return mask
}

func (b *backend) restore(p *greeter) {
	p.phase = "loading"
	p.message = "Connecting to greetd…"
	for i, d := range b.desktops {
		p.sessionNames = append(p.sessionNames, d.Name)
		if d.ID == b.savedID {
			p.session.Select(i)
		}
	}
	p.selected = -1
	username := b.savedUser
	if username == "" && len(b.users) > 0 {
		username = b.users[0].Username
	}
	for i, u := range b.users {
		p.tiles = append(p.tiles, tile{
			id: ui.ID(fmt.Sprintf("account-%d", i)), label: u.Name,
			username: u.Username, picture: portrait(u.Picture),
		})
		if u.Username == username {
			p.selected = i
		}
	}
	if username == "" {
		p.selected = len(p.tiles)
	}
	p.name.SetText(username)
}

func (b *backend) start(p *greeter) {
	w := p.window
	done := make(chan struct{})
	b.workers.Go(func() {
		// Signal cancellation must reach greetd without waiting for SDL teardown.
		select {
		case <-done:
			return
		case <-b.ctx.Done():
		}
		b.face.Disarm()
		select {
		case b.commands <- login.Command{Kind: "shutdown"}:
		case <-done:
		}
		w.Close()
	})
	b.workers.Go(func() {
		defer close(done)
		defer b.face.Disarm()
		b.launched = login.Run(b.options.socket, b.commands, func(event login.Event) {
			switch event.State {
			case idle, "cancelling", "starting", "handoff", "disconnected":
				b.face.Disarm()
			}
			p.post(func() { p.receive(event) })
		})
		w.Close()
	})
	b.workers.Go(func() {
		caps := desktop.Capabilities(b.ctx)
		p.post(func() { b.capabilities = caps })
	})
	b.workers.Go(func() {
		b.face.Run(b.ctx, func(event desktop.FaceEvent) {
			p.post(func() {
				b.enrollment = event
				if p.phase == waiting && event.Feedback != "" {
					p.message = event.Feedback
				}
			})
		})
	})
	b.face.Check(p.name.Text())
	for _, user := range b.users {
		b.face.Check(user.Username)
	}
}

// Never continue with a lost prompt. A window failure must also stop the worker.
func (p *greeter) post(update func()) {
	err := p.window.Post(func() error { update(); return nil })
	if err != nil && !errors.Is(err, weld.ErrWindowClosed) {
		log.Print("Cannot deliver greeter update")
		p.window.Close()
	}
}

// A window close must also wait for cleanup or an in-flight handoff.
func (b *backend) shutdown() bool {
	if b.checkTimer != nil {
		b.checkTimer.Stop()
	}
	b.stop()
	b.face.Disarm()
	b.workers.Wait()
	if b.launched && b.options.stateDir != "" {
		if err := state.Save(b.options.stateDir, b.savedID, b.savedUser); err != nil {
			log.Print("Could not save login preferences")
		}
	}
	return b.launched
}

func (p *greeter) nameChanged(name string) {
	b := p.live
	if b == nil {
		return
	}
	if b.checkTimer != nil {
		b.checkTimer.Stop()
	}
	if accounts.ValidUsername(name) {
		b.checkTimer = time.AfterFunc(350*time.Millisecond, func() { b.face.Check(name) })
	}
}

func (p *greeter) faceOffered() bool {
	b := p.live
	if b == nil || !b.enrollment.Available || len(b.desktops) == 0 || !slices.Contains(b.enrollment.Users, p.name.Text()) {
		return false
	}
	// PAM does not distinguish passwords from later masked factors.
	return p.phase == idle || (p.phase == secret && b.token != 0 && !b.secretSubmitted && b.savedUser == p.name.Text())
}

func (p *greeter) requestFace() {
	if p.confirm != "" || !p.faceOffered() {
		return
	}
	if p.phase == idle {
		p.begin(true)
		return
	}
	// Consent belongs to a fresh greetd request, never the active prompt.
	user, session := p.live.savedUser, p.live.savedID
	p.deferIntent(func() {
		index := p.session.Selected()
		if p.name.Text() != user || !p.faceOffered() || index < 0 || index >= len(p.live.desktops) || p.live.desktops[index].ID != session {
			p.message = "Face sign-in unavailable. Sign in again."
			p.focusIdentity()
			return
		}
		p.begin(true)
	})
}

func (p *greeter) interactive() bool {
	switch p.phase {
	case idle, waiting, secret, "visible", "info", "error", "cancelling", result:
		return true
	}
	return false
}

func (p *greeter) send(cmd login.Command) {
	select {
	case p.live.commands <- cmd:
	default:
		p.live.pending = nil
		p.live.face.Disarm()
		p.live.stop()
	}
}

func (p *greeter) begin(face bool) {
	b := p.live
	if b == nil || p.phase != idle || p.confirm != "" || face && !p.faceOffered() {
		return
	}
	user := p.name.Text()
	index := p.session.Selected()
	if index < 0 || index >= len(b.desktops) {
		p.message = "No trusted Wayland session is available."
		return
	}
	if !accounts.ValidUsername(user) {
		p.message = "Enter a valid username."
		p.focus("username")
		return
	}
	d := b.desktops[index]
	b.savedUser, b.savedID = user, d.ID
	b.secretSubmitted = false
	p.session.SetOpen(false)
	p.clearAnswer()
	p.phase = waiting
	p.message = "Waiting for authentication…"
	if face {
		b.face.Arm(user)
	}
	p.send(login.Command{Kind: "begin", Username: user, SessionCommand: d.Command, Env: d.Env})
}

func (p *greeter) respond() {
	b := p.live
	if b.token == 0 {
		return
	}
	cmd := login.Command{Kind: "answer", Token: b.token}
	switch p.phase {
	case secret:
		b.secretSubmitted = true
		cmd.Text = p.password.Text()
	case "visible":
		cmd.Text = p.answer.Text()
	case "info", "error": // greetd expects a null response for acknowledgments.
	default:
		return
	}
	p.clearAnswer()
	b.token = 0
	b.prompt = ""
	p.phase = waiting
	p.message = "Waiting for authentication…"
	p.send(cmd)
}

// Keep only the latest action. Never queue a PAM answer.
func (p *greeter) deferIntent(next func()) {
	if !p.interactive() || p.phase == idle {
		return
	}
	b := p.live
	b.pending = next
	if p.phase == "cancelling" {
		return
	}
	b.face.Disarm()
	b.token = 0
	b.prompt = ""
	p.clearAnswer()
	p.phase = "cancelling"
	p.message = "Waiting for authentication cleanup…"
	p.send(login.Command{Kind: "cancel"})
}

func (p *greeter) receive(e login.Event) {
	b := p.live
	initial := p.phase == "loading"
	switch e.State {
	case "disconnected", "starting", "handoff":
		b.pending = nil
	case idle:
	case "cancelling":
		if p.phase == "starting" {
			return
		}
	default:
		if p.phase == "cancelling" || p.phase == "starting" {
			return
		}
	}
	p.clearAnswer()
	b.token = e.Token
	b.prompt = e.Prompt
	p.phase = e.State
	p.message = e.Message
	switch p.phase {
	case idle:
		if b.pending != nil {
			next := b.pending
			b.pending = nil
			next()
			return
		}
		if len(b.desktops) == 0 {
			p.message = "No trusted Wayland sessions are installed."
		} else if initial && !p.manual() {
			p.message = ""
		}
		p.focusIdentity()
	case secret:
		p.focus("password")
	case "visible":
		p.focus("answer")
	case "info", "error":
		p.focus("continue")
	case "disconnected":
		p.focus("exit")
	}
}

func (p *greeter) canPower(i int) bool {
	return i >= 0 && i < len(actions) && p.interactive() && (p.live == nil || p.live.capabilities&(1<<i) != 0)
}

func (p *greeter) runPower(action string) {
	i := slices.Index(actions, action)
	if p.phase != idle || !p.canPower(i) || i != 0 && p.confirm != action {
		return
	}
	b := p.live
	p.confirm = ""
	p.phase = "power"
	p.message = "Requesting power action…"
	b.workers.Go(func() {
		err := desktop.Power(b.ctx, i)
		p.post(func() {
			p.phase = idle
			p.message = "Power request sent."
			if err != nil {
				p.message = "Power request failed. No fallback was attempted."
				if errors.Is(err, context.DeadlineExceeded) {
					p.message = "Power request timed out. Its outcome is unknown."
				}
			}
			p.focusIdentity()
		})
	})
}
