//! zdr face-authentication consent agent, over the system bus.
//!
//! Verification never lives here: greetd runs PAM, `pam_zdr` asks the
//! `zdrd` daemon, and the daemon alone opens cameras. Before login no
//! per-user session agent can exist, so the greeter registers as the
//! daemon's greeter agent and supplies the consent click. The click is
//! the intent; the face match inside PAM is still the credential.
//!
//! Registration is gated on the daemon accepting this process as its
//! greeter (probed with `HasTemplates`, which only root and the
//! greeter uid may call). A greeter running as any other account —
//! tests, development runs — must never replace a desktop user's own
//! registered agent, so it stays completely inactive instead.

use crate::controller::Event;
use std::{
    collections::BTreeSet,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
        mpsc as std_mpsc,
    },
    time::Duration,
};
use tokio::sync::mpsc;
use zbus::{Connection, Message, Proxy, export::futures_core::Stream};

const DESTINATION: &str = "org.zdr.Authenticator";
const PATH: &str = "/org/zdr/Authenticator";
const SERVICE: &str = "greetd";
const SETUP_TIMEOUT: Duration = Duration::from_secs(3);
const CALL_TIMEOUT: Duration = Duration::from_secs(5);

struct Inner {
    available: AtomicBool,
    armed: Mutex<Option<String>>,
    active: Mutex<Option<String>>,
    checks: mpsc::Sender<String>,
}

/// Shared handle between the controller and the bus agent task.
#[derive(Clone)]
pub struct Face {
    inner: Arc<Inner>,
}

impl Face {
    pub fn new() -> (Self, mpsc::Receiver<String>) {
        let (checks, rx) = mpsc::channel(16);
        (
            Self {
                inner: Arc::new(Inner {
                    available: AtomicBool::new(false),
                    armed: Mutex::new(None),
                    active: Mutex::new(None),
                    checks,
                }),
            },
            rx,
        )
    }

    /// Arm one-shot consent for `username`'s next greetd request. A
    /// no-op unless the agent task confirmed it may act as greeter.
    pub fn arm(&self, username: &str) {
        if self.inner.available.load(Ordering::Acquire) {
            *self.inner.armed.lock().unwrap() = Some(username.to_string());
        }
    }

    /// Clear any armed consent and feedback tracking for this attempt.
    pub fn disarm(&self) {
        *self.inner.armed.lock().unwrap() = None;
        *self.inner.active.lock().unwrap() = None;
    }

    /// Ask the agent task whether `username` is enrolled. Non-blocking;
    /// results arrive as [`Event::Face`] updates.
    pub fn check(&self, username: String) {
        let _ = self.inner.checks.try_send(username);
    }

    /// Decide a consent request. Approval consumes the armed username
    /// exactly once and marks the request active for feedback.
    fn decide(&self, request_id: &str, username: &str, service: &str) -> bool {
        let mut armed = self.inner.armed.lock().unwrap();
        if !consent_approved(armed.as_deref(), username, service) {
            return false;
        }
        *armed = None;
        *self.inner.active.lock().unwrap() = Some(request_id.to_string());
        true
    }

    /// Feedback worth showing for the active request, if any. Terminal
    /// kinds clear the active request so later signals stay silent.
    fn feedback(&self, request_id: &str, kind: &str) -> Option<&'static str> {
        let mut active = self.inner.active.lock().unwrap();
        if active.as_deref() != Some(request_id) {
            return None;
        }
        let text = feedback_text(kind)?;
        if matches!(kind, "matched" | "not-matched" | "error") {
            *active = None;
        }
        Some(text)
    }
}

/// The consent rule: approve only an explicitly armed username on the
/// greetd service. Everything else is answered "no" immediately, so a
/// password-intent attempt falls through without waiting out the
/// daemon's consent timeout.
fn consent_approved(armed: Option<&str>, username: &str, service: &str) -> bool {
    armed == Some(username) && service == SERVICE
}

/// Fixed display text per daemon feedback kind. The free-form daemon
/// message is never shown; unknown kinds stay silent.
fn feedback_text(kind: &str) -> Option<&'static str> {
    Some(match kind {
        "capturing" => "Look at the camera…",
        "no-face" => "No face in view…",
        "multiple-faces" => "Multiple faces in view…",
        "too-dark" => "Too dark to recognize a face…",
        "too-bright" => "Too bright to recognize a face…",
        "matched" => "Face matched.",
        "not-matched" => "Face not recognized.",
        "error" => "Face recognition failed.",
        _ => return None,
    })
}

/// Username for a uid from passwd-format text (pure, for tests).
fn user_for_uid_in(passwd: &str, uid: u32) -> Option<String> {
    passwd.lines().find_map(|line| {
        let mut fields = line.split(':');
        let name = fields.next()?;
        fields.next()?;
        (fields.next()?.parse::<u32>().ok()? == uid).then(|| name.to_string())
    })
}

fn own_username() -> Option<String> {
    let passwd = std::fs::read_to_string("/etc/passwd").ok()?;
    user_for_uid_in(&passwd, rustix::process::geteuid().as_raw())
}

async fn proxy(connection: &Connection) -> zbus::Result<Proxy<'_>> {
    Proxy::new(connection, DESTINATION, PATH, DESTINATION).await
}

/// Signal bodies are fixed string tuples; anything else is ignored.
fn request_args(message: &Message) -> Option<(String, String, String)> {
    let (id, user, service, ..) = message
        .body()
        .deserialize::<(String, String, String, String, String)>()
        .ok()?;
    Some((id, user, service))
}

fn feedback_args(message: &Message) -> Option<(String, String)> {
    let (id, kind, _) = message
        .body()
        .deserialize::<(String, String, String)>()
        .ok()?;
    Some((id, kind))
}

/// Run the greeter agent until the system-bus connection ends. Any
/// failure disables face sign-in for this process lifetime; password
/// sign-in is never affected. There is no reconnect loop.
pub async fn run(
    face: Face,
    checks: mpsc::Receiver<String>,
    events: std_mpsc::Sender<Event>,
    candidates: Vec<String>,
) {
    if let Err(reason) = agent(&face, checks, &events, candidates).await {
        eprintln!("zdr: {reason}; face sign-in unavailable");
        face.inner.available.store(false, Ordering::Release);
        let _ = events.send(Event::Face {
            available: false,
            users: Vec::new(),
        });
    }
}

async fn agent(
    face: &Face,
    mut checks: mpsc::Receiver<String>,
    events: &std_mpsc::Sender<Event>,
    candidates: Vec<String>,
) -> Result<(), &'static str> {
    let connection = tokio::time::timeout(SETUP_TIMEOUT, Connection::system())
        .await
        .map_err(|_| "system bus timed out")?
        .map_err(|_| "system bus unavailable")?;
    let calls = proxy(&connection)
        .await
        .map_err(|_| "zdr proxy unavailable")?;
    // The first method call also activates the daemon if needed.
    tokio::time::timeout(
        SETUP_TIMEOUT,
        calls.call::<_, _, (String, bool)>("ServerInfo", &()),
    )
    .await
    .map_err(|_| "zdr daemon timed out")?
    .map_err(|_| "zdr daemon unavailable")?;
    // Only the daemon's configured greeter uid (or root) may probe
    // enrollment. Refuse to register as anybody else: a per-user
    // registration would replace that user's desktop consent agent.
    let own = own_username().ok_or("cannot resolve the greeter account")?;
    tokio::time::timeout(
        SETUP_TIMEOUT,
        calls.call::<_, _, bool>("HasTemplates", &(own.as_str(),)),
    )
    .await
    .map_err(|_| "zdr daemon timed out")?
    .map_err(|_| "this process is not the daemon's greeter")?;
    // Subscribe before registering so no request signal is missed.
    let requests_proxy = proxy(&connection)
        .await
        .map_err(|_| "zdr proxy unavailable")?;
    let feedback_proxy = proxy(&connection)
        .await
        .map_err(|_| "zdr proxy unavailable")?;
    let mut requested = Box::pin(
        requests_proxy
            .receive_signal("AuthRequested")
            .await
            .map_err(|_| "cannot subscribe to zdr requests")?,
    );
    let mut feedback = Box::pin(
        feedback_proxy
            .receive_signal("AuthFeedback")
            .await
            .map_err(|_| "cannot subscribe to zdr feedback")?,
    );
    tokio::time::timeout(SETUP_TIMEOUT, calls.call::<_, _, ()>("RegisterAgent", &()))
        .await
        .map_err(|_| "zdr daemon timed out")?
        .map_err(|_| "greeter agent registration failed")?;
    face.inner.available.store(true, Ordering::Release);
    let _ = events.send(Event::Face {
        available: true,
        users: Vec::new(),
    });

    let mut enrolled: BTreeSet<String> = BTreeSet::new();
    let mut checked: BTreeSet<String> = BTreeSet::new();
    for user in candidates {
        check(&calls, events, &mut enrolled, &mut checked, user).await;
    }
    loop {
        tokio::select! {
            message = std::future::poll_fn(|cx| Pin::new(&mut requested).poll_next(cx)) => {
                let Some(message) = message else {
                    return Err("zdr signal stream ended");
                };
                let Some((id, user, service)) = request_args(&message) else {
                    continue;
                };
                // Only greetd requests are ours to answer; the daemon
                // enforces the same rule before accepting a response.
                if service != SERVICE {
                    continue;
                }
                let approved = face.decide(&id, &user, &service);
                let result = tokio::time::timeout(
                    CALL_TIMEOUT,
                    calls.call::<_, _, ()>("Respond", &(id.as_str(), approved)),
                )
                .await;
                if !matches!(result, Ok(Ok(()))) {
                    eprintln!("zdr: consent response failed");
                }
            }
            message = std::future::poll_fn(|cx| Pin::new(&mut feedback).poll_next(cx)) => {
                let Some(message) = message else {
                    return Err("zdr signal stream ended");
                };
                let Some((id, kind)) = feedback_args(&message) else {
                    continue;
                };
                if let Some(text) = face.feedback(&id, &kind) {
                    let _ = events.send(Event::FaceFeedback(text.to_string()));
                }
            }
            user = checks.recv() => {
                let Some(user) = user else {
                    return Ok(());
                };
                check(&calls, events, &mut enrolled, &mut checked, user).await;
            }
        }
    }
}

async fn check(
    calls: &Proxy<'_>,
    events: &std_mpsc::Sender<Event>,
    enrolled: &mut BTreeSet<String>,
    checked: &mut BTreeSet<String>,
    user: String,
) {
    if !checked.insert(user.clone()) {
        return;
    }
    let has = tokio::time::timeout(
        CALL_TIMEOUT,
        calls.call::<_, _, bool>("HasTemplates", &(user.as_str(),)),
    )
    .await;
    if matches!(has, Ok(Ok(true))) && enrolled.insert(user) {
        let _ = events.send(Event::Face {
            available: true,
            users: enrolled.iter().cloned().collect(),
        });
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn consent_requires_armed_user_and_greetd_service() {
        assert!(consent_approved(Some("alice"), "alice", "greetd"));
        assert!(!consent_approved(Some("alice"), "alice", "sudo"));
        assert!(!consent_approved(Some("alice"), "bob", "greetd"));
        assert!(!consent_approved(None, "alice", "greetd"));
    }

    #[test]
    fn decide_consumes_arm_and_tracks_feedback() {
        let (face, _rx) = Face::new();
        face.inner.available.store(true, Ordering::Release);
        // Unarmed attempts are denied and never track feedback.
        assert!(!face.decide("id0", "alice", "greetd"));
        assert_eq!(face.feedback("id0", "capturing"), None);

        face.arm("alice");
        assert!(face.decide("id1", "alice", "greetd"));
        assert_eq!(
            face.feedback("id1", "capturing"),
            Some("Look at the camera…")
        );
        assert_eq!(face.feedback("other", "capturing"), None);
        // One-shot: the same arm never approves a second request.
        assert!(!face.decide("id2", "alice", "greetd"));
        // Terminal feedback ends tracking for the active request.
        assert_eq!(face.feedback("id1", "matched"), Some("Face matched."));
        assert_eq!(face.feedback("id1", "capturing"), None);

        // Disarm drops a pending arm before any request arrives.
        face.arm("alice");
        face.disarm();
        assert!(!face.decide("id3", "alice", "greetd"));
    }

    #[test]
    fn unknown_feedback_kinds_stay_silent() {
        assert_eq!(feedback_text("stored"), None);
        assert_eq!(feedback_text("bogus"), None);
        assert_eq!(feedback_text("no-face"), Some("No face in view…"));
    }

    #[test]
    fn passwd_lookup_matches_uid_field() {
        let passwd = "root:x:0:0::/root:/bin/bash\ngreeter:x:961:961::/:/usr/bin/nologin\n";
        assert_eq!(user_for_uid_in(passwd, 961).as_deref(), Some("greeter"));
        assert_eq!(user_for_uid_in(passwd, 1000), None);
        assert_eq!(user_for_uid_in("broken line\n", 0), None);
    }
}
