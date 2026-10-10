use super::{
    config::{self, Config},
    policy::{self, Head, Setting},
    protocol::{Outcome, Snapshot, State},
};
use std::{
    ffi::OsStr,
    io,
    os::unix::net::UnixStream,
    path::PathBuf,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc,
    },
    thread,
    time::{Duration, Instant},
};
use wayland_client::{Connection, EventQueue};
use wayland_protocols_wlr::output_management::v1::client::zwlr_output_configuration_v1::ZwlrOutputConfigurationV1;

const BUDGET: Duration = Duration::from_millis(1500);
const DEBOUNCE: Duration = Duration::from_millis(150);
const SHUTDOWN: Duration = Duration::from_millis(250);

pub struct Worker {
    stop: Arc<AtomicBool>,
    done: mpsc::Receiver<()>,
    thread: Option<thread::JoinHandle<()>>,
}
impl Drop for Worker {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Release);
        if self.done.recv_timeout(SHUTDOWN).is_ok() {
            if let Some(thread) = self.thread.take()
                && thread.is_finished()
            {
                // The completion message precedes thread return: never perform
                // an unbounded join if that last scheduling step is delayed.
                let _ = thread.join();
            }
        } else {
            eprintln!("display: shutdown deadline; detached disabled worker");
        }
    }
}

/// Called only in real mode, before Qt. Never consumes or mutates WAYLAND_SOCKET.
pub fn start() -> Worker {
    let started = Instant::now();
    let path = socket_path(
        std::env::var_os("WAYLAND_DISPLAY").as_deref(),
        std::env::var_os("XDG_RUNTIME_DIR").as_deref(),
    );
    let paths = config::paths(
        std::env::var_os("XDG_CONFIG_HOME").as_deref(),
        std::env::var_os("HOME").as_deref(),
        crate::backend::skip_system_config(),
    );
    spawn(started, move || {
        let config = config::load(&paths);
        if !config.enabled {
            return Ok(None);
        }
        let socket = connect(&path.ok_or("no independent display socket")?)
            .map_err(|_| "cannot connect independent display socket")?;
        let conn =
            Connection::from_socket(socket).map_err(|_| "cannot initialize Wayland connection")?;
        Ok(Some((conn, config)))
    })
}
fn spawn(
    started: Instant,
    setup: impl FnOnce() -> Result<Option<(Connection, Config)>, &'static str> + Send + 'static,
) -> Worker {
    let stop = Arc::new(AtomicBool::new(false));
    let flag = stop.clone();
    let (ready_tx, ready_rx) = mpsc::channel();
    let (done_tx, done) = mpsc::channel();
    let thread = thread::spawn(move || {
        let result = setup().and_then(|setup| {
            if let Some((conn, config)) = setup {
                run(conn, config, &flag, &ready_tx, started, BUDGET, DEBOUNCE)
            } else {
                Ok(())
            }
        });
        if let Err(error) = result {
            eprintln!("display: {error}; continuing login without output management");
        }
        let _ = ready_tx.send(());
        let _ = done_tx.send(());
    });
    if ready_rx
        .recv_timeout(BUDGET.saturating_sub(started.elapsed()))
        .is_err()
    {
        stop.store(true, Ordering::Release);
        eprintln!("display: startup deadline; continuing login without output management");
    }
    Worker {
        stop,
        done,
        thread: Some(thread),
    }
}

fn socket_path(display: Option<&OsStr>, runtime: Option<&OsStr>) -> Option<PathBuf> {
    let display = PathBuf::from(
        display
            .filter(|s| !s.is_empty())
            .unwrap_or(OsStr::new("wayland-0")),
    );
    if display.is_absolute() {
        return Some(display);
    }
    let runtime = PathBuf::from(runtime?);
    runtime.is_absolute().then(|| runtime.join(display))
}
fn connect(path: &std::path::Path) -> io::Result<UnixStream> {
    let socket = rustix::net::socket_with(
        rustix::net::AddressFamily::UNIX,
        rustix::net::SocketType::STREAM,
        rustix::net::SocketFlags::CLOEXEC | rustix::net::SocketFlags::NONBLOCK,
        None,
    )?;
    rustix::net::connect(&socket, &rustix::net::SocketAddrUnix::new(path)?)?;
    Ok(UnixStream::from(socket))
}

struct Transaction {
    object: Option<ZwlrOutputConfigurationV1>,
    base: Snapshot,
    proposal: Vec<Setting>,
    phase: Phase,
}
#[derive(PartialEq, Eq)]
enum Phase {
    Test,
    Apply,
    Settle(u64),
}

/// True only when all differences could be our scale/position writes. A mode,
/// identity, hotplug, transform, or metadata change must get a fresh decision.
fn own_changes(base: &[Head], effective: &[Head], proposal: &[Setting]) -> bool {
    if base.len() != effective.len() {
        return false;
    }
    base.iter()
        .zip(effective)
        .zip(proposal)
        .all(|((before, after), request)| {
            let mut expected = before.clone();
            if request.scale != before.scale {
                expected.scale = after.scale;
            }
            if request.position.0 != before.position.0 {
                expected.position.0 = after.position.0;
            }
            if request.position.1 != before.position.1 {
                expected.position.1 = after.position.1;
            }
            expected == *after
        })
}
fn announce(heads: &[Head], config: &Config) {
    for head in heads.iter().filter(|h| h.enabled).take(32) {
        let d = policy::decide(config, head);
        // Connector only; never print make/model/serial or unbounded server strings.
        let name: String = head
            .name
            .chars()
            .filter(|c| !c.is_control())
            .take(64)
            .collect();
        eprintln!(
            "display: {name} pixels={:?} mm={:?} ppi={:?} source={} requested={:.4} effective={:.4}",
            d.pixels,
            head.mm,
            d.ppi.map(|v| v.round()),
            d.source,
            policy::scale(d.scale),
            policy::scale(head.scale)
        );
    }
}

fn run(
    conn: Connection,
    config: Config,
    stop: &AtomicBool,
    ready: &mpsc::Sender<()>,
    started: Instant,
    budget: Duration,
    debounce: Duration,
) -> Result<(), &'static str> {
    let mut queue = conn.new_event_queue::<State>();
    let qh = queue.handle();
    let mut state = State::default();
    conn.display().get_registry(&qh, ());
    conn.display().sync(&qh, 0);
    let mut initial = true;
    let mut deadline = Some(started + budget);
    let mut transaction: Option<Transaction> = None;
    let mut suppressed: Option<Vec<Head>> = None;
    let mut cancelled_revision = None;
    let mut observed_revision = None;
    let mut sync_token = 0;
    loop {
        if stop.load(Ordering::Acquire) {
            return Ok(());
        }
        if deadline.is_some_and(|end| Instant::now() >= end) {
            return Err("transaction deadline");
        }
        queue
            .dispatch_pending(&mut state)
            .map_err(|_| "Wayland dispatch failed")?;
        if state.stopped {
            return Err("output manager finished");
        }
        if state.dirty && deadline.is_none() {
            deadline = Some(Instant::now() + budget);
        }
        if state.syncs.contains(&0) && state.manager.is_none() {
            return Err("output management unsupported");
        }
        if let Some(mut tx) = transaction.take() {
            if let Some(object) = &tx.object
                && let Some(index) = state.replies.iter().position(|(p, _)| p == object)
            {
                let (object, outcome) = state.replies.remove(index).unwrap();
                object.destroy();
                tx.object = None;
                match (&tx.phase, outcome) {
                    (Phase::Test, Outcome::Succeeded) if state.valid(&tx.base) => {
                        if stop.load(Ordering::Acquire)
                            || deadline.is_some_and(|end| Instant::now() >= end)
                        {
                            return Err("deadline before apply");
                        }
                        if let Some(object) = state.configure(&tx.base, &tx.proposal, &qh) {
                            object.apply();
                            tx.object = Some(object);
                            tx.phase = Phase::Apply;
                        }
                    }
                    (Phase::Apply, Outcome::Succeeded) => {
                        sync_token += 1;
                        conn.display().sync(&qh, sync_token);
                        tx.phase = Phase::Settle(sync_token);
                    }
                    (_, Outcome::Failed) => {
                        eprintln!(
                            "display: compositor rejected {}",
                            if tx.phase == Phase::Test {
                                "test"
                            } else {
                                "apply"
                            }
                        );
                        suppressed = Some(tx.base.heads.clone());
                    }
                    (_, Outcome::Cancelled) => {
                        eprintln!("display: configuration cancelled; awaiting coherent state");
                        // Cancellation invalidates the token, not the proposal.
                        // Wait for another done, even if head properties match.
                        cancelled_revision = Some(tx.base.revision);
                    }
                    _ => {}
                }
            }
            let settled = if let Phase::Settle(token) = tx.phase {
                if state.syncs.contains(&token) && !state.dirty {
                    if let Some(snapshot) = &state.snapshot {
                        announce(&snapshot.heads, &config);
                        if own_changes(&tx.base.heads, &snapshot.heads, &tx.proposal) {
                            suppressed = Some(snapshot.heads.clone());
                        }
                    }
                    true
                } else {
                    false
                }
            } else {
                false
            };
            if !settled && (tx.object.is_some() || matches!(tx.phase, Phase::Settle(_))) {
                transaction = Some(tx);
            }
        }
        if transaction.is_none()
            && !state.dirty
            && let Some(snapshot) = &state.snapshot
            && cancelled_revision != Some(snapshot.revision)
        {
            let changed = observed_revision != Some(snapshot.revision);
            if changed && deadline.is_none() {
                deadline = Some(Instant::now() + budget);
            }
            let quiet = observed_revision.is_none()
                || state.changed_at.is_some_and(|t| t.elapsed() >= debounce);
            if quiet {
                observed_revision = Some(snapshot.revision);
                let proposal = if suppressed.as_ref() == Some(&snapshot.heads) {
                    None
                } else {
                    match policy::propose(&config, &snapshot.heads) {
                        Ok(p)
                            if p.iter().zip(&snapshot.heads).any(|(p, h)| {
                                p.enabled && (p.scale != h.scale || p.position != h.position)
                            }) =>
                        {
                            Some(p)
                        }
                        Ok(_) => None,
                        Err(reason) => {
                            eprintln!("display: {reason}; preserving layout");
                            suppressed = Some(snapshot.heads.clone());
                            None
                        }
                    }
                };
                if let Some(proposal) = proposal {
                    announce(&snapshot.heads, &config);
                    if let Some(object) = state.configure(snapshot, &proposal, &qh) {
                        object.test();
                        transaction = Some(Transaction {
                            object: Some(object),
                            base: snapshot.clone(),
                            proposal,
                            phase: Phase::Test,
                        });
                    }
                } else {
                    if initial || changed {
                        announce(&snapshot.heads, &config);
                    }
                    if initial {
                        let _ = ready.send(());
                        initial = false;
                    }
                    deadline = None;
                }
            }
        }
        // A sync is a one-shot readback barrier, not an ever-growing history.
        state.syncs.retain(|token| {
            *token == 0
                || transaction
                    .as_ref()
                    .is_some_and(|tx| tx.phase == Phase::Settle(*token))
        });
        if stop.load(Ordering::Acquire) {
            return Ok(());
        }
        if deadline.is_some_and(|end| Instant::now() >= end) {
            return Err("deadline before flush");
        }
        pump(&conn, &mut queue)?;
    }
}

fn pump(conn: &Connection, queue: &mut EventQueue<State>) -> Result<(), &'static str> {
    let writable = match conn.flush() {
        Ok(()) => false,
        Err(wayland_client::backend::WaylandError::Io(e))
            if e.kind() == io::ErrorKind::WouldBlock =>
        {
            true
        }
        Err(_) => return Err("Wayland transport lost"),
    };
    let Some(guard) = queue.prepare_read() else {
        return Ok(());
    };
    let mut events = rustix::event::PollFlags::IN;
    if writable {
        events |= rustix::event::PollFlags::OUT;
    }
    let mut fds = [rustix::event::PollFd::new(conn, events)];
    match rustix::event::poll(
        &mut fds,
        Some(&rustix::event::Timespec {
            tv_sec: 0,
            tv_nsec: 10_000_000,
        }),
    ) {
        Ok(_) => {}
        Err(rustix::io::Errno::INTR) => return Ok(()),
        Err(_) => return Err("Wayland poll failed"),
    }
    if fds[0].revents().intersects(
        rustix::event::PollFlags::IN
            | rustix::event::PollFlags::HUP
            | rustix::event::PollFlags::ERR,
    ) {
        match guard.read() {
            Ok(_) => {}
            Err(wayland_client::backend::WaylandError::Io(e))
                if e.kind() == io::ErrorKind::WouldBlock => {}
            Err(_) => return Err("Wayland transport lost"),
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests;
