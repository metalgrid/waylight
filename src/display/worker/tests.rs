//! Every connection is a private socket pair. No test reads display environment.
use super::*;
use std::collections::BTreeMap;
use wayland_protocols_wlr::output_management::v1::server::{
    zwlr_output_configuration_head_v1 as output, zwlr_output_configuration_v1 as configuration,
    zwlr_output_head_v1 as head, zwlr_output_manager_v1 as manager, zwlr_output_mode_v1 as mode,
};
use wayland_server::{
    Client, DataInit, Dispatch, Display, DisplayHandle, GlobalDispatch, New, Resource,
};

#[derive(Clone, Copy, PartialEq, Eq, Default)]
enum Behavior {
    #[default]
    Success,
    Round,
    FailTest,
    FailApply,
    Cancel,
    CancelOnce,
    Stall,
    StaleTest,
    FinishTest,
    PartialTest,
    FinishModeTest,
    StallApply,
    ModeApply,
    HotplugApply,
}
type Requested = (bool, Option<f64>, Option<(i32, i32)>);
#[derive(Default, Debug)]
struct Record {
    serial: u32,
    settings: BTreeMap<usize, Requested>,
    action: Option<&'static str>,
}
#[derive(Default)]
struct Fake {
    manager: Option<manager::ZwlrOutputManagerV1>,
    heads: Vec<head::ZwlrOutputHeadV1>,
    modes: Vec<mode::ZwlrOutputModeV1>,
    records: Vec<Record>,
    behavior: Behavior,
    omit_done: bool,
    serial: u32,
}
impl Fake {
    fn add(&mut self, client: &Client, dh: &DisplayHandle, enabled: bool) {
        let index = self.heads.len();
        let head = client
            .create_resource::<head::ZwlrOutputHeadV1, _, Self>(dh, 4, index)
            .unwrap();
        let mode = client
            .create_resource::<mode::ZwlrOutputModeV1, _, Self>(dh, 3, ())
            .unwrap();
        self.manager.as_ref().unwrap().head(&head);
        head.name(format!("TEST-{index}"));
        head.make("Fake".into());
        head.model("Private".into());
        head.serial_number("NEVER-LOG-THIS-SERIAL".into());
        head.physical_size(600, 340);
        head.mode(&mode);
        mode.size(3840, 2160);
        mode.refresh(60000);
        mode.preferred();
        head.enabled(i32::from(enabled));
        if enabled {
            head.current_mode(&mode);
            head.position(0, 0);
            head.transform(wayland_server::protocol::wl_output::Transform::Normal);
            head.scale(1.0);
            head.adaptive_sync(head::AdaptiveSyncState::Enabled);
        }
        self.heads.push(head);
        self.modes.push(mode);
    }
    fn done(&mut self) {
        self.serial = self.serial.wrapping_add(1);
        self.manager.as_ref().unwrap().done(self.serial);
    }
}
impl GlobalDispatch<manager::ZwlrOutputManagerV1, ()> for Fake {
    fn bind(
        s: &mut Self,
        dh: &DisplayHandle,
        client: &Client,
        new: New<manager::ZwlrOutputManagerV1>,
        _: &(),
        init: &mut DataInit<'_, Self>,
    ) {
        s.manager = Some(init.init(new, ()));
        s.add(client, dh, true);
        s.add(client, dh, false);
        if !s.omit_done {
            s.done();
        }
    }
}
impl Dispatch<manager::ZwlrOutputManagerV1, ()> for Fake {
    fn request(
        s: &mut Self,
        _: &Client,
        _: &manager::ZwlrOutputManagerV1,
        r: manager::Request,
        _: &(),
        _: &DisplayHandle,
        init: &mut DataInit<'_, Self>,
    ) {
        match r {
            manager::Request::CreateConfiguration { id, serial } => {
                let index = s.records.len();
                s.records.push(Record {
                    serial,
                    ..Default::default()
                });
                init.init(id, index);
            }
            manager::Request::Stop => {}
            _ => panic!("unexpected manager request"),
        }
    }
}
impl Dispatch<configuration::ZwlrOutputConfigurationV1, usize> for Fake {
    fn request(
        s: &mut Self,
        client: &Client,
        resource: &configuration::ZwlrOutputConfigurationV1,
        r: configuration::Request,
        index: &usize,
        dh: &DisplayHandle,
        init: &mut DataInit<'_, Self>,
    ) {
        match r {
            configuration::Request::EnableHead { id, head } => {
                let head = *head.data::<usize>().unwrap();
                assert!(
                    s.records[*index]
                        .settings
                        .insert(head, (true, None, None))
                        .is_none()
                );
                init.init(id, (*index, head));
            }
            configuration::Request::DisableHead { head } => {
                let head = *head.data::<usize>().unwrap();
                assert!(
                    s.records[*index]
                        .settings
                        .insert(head, (false, None, None))
                        .is_none()
                );
            }
            configuration::Request::Test | configuration::Request::Apply => {
                let test = matches!(r, configuration::Request::Test);
                assert!(s.records[*index].action.is_none(), "configuration reused");
                s.records[*index].action = Some(if test { "test" } else { "apply" });
                assert_eq!(
                    s.records[*index].settings.len(),
                    s.heads.len(),
                    "missing head"
                );
                assert_eq!(s.records[*index].serial, s.serial, "stale serial sent");
                if test {
                    match s.behavior {
                        Behavior::FailTest => resource.failed(),
                        Behavior::Cancel => resource.cancelled(),
                        Behavior::CancelOnce if *index == 0 => {
                            s.serial = 0;
                            s.done();
                            resource.cancelled();
                        }
                        Behavior::Stall => {}
                        Behavior::StaleTest if *index == 0 => {
                            s.modes[0].refresh(75000);
                            s.done();
                            resource.succeeded();
                        }
                        Behavior::PartialTest if *index == 0 => {
                            s.modes[0].refresh(75000);
                            resource.succeeded();
                        }
                        Behavior::FinishModeTest if *index == 0 => {
                            s.modes[0].finished();
                            let mode = client
                                .create_resource::<mode::ZwlrOutputModeV1, _, Self>(dh, 3, ())
                                .unwrap();
                            s.heads[0].mode(&mode);
                            mode.size(3840, 2160);
                            s.heads[0].current_mode(&mode);
                            s.modes[0] = mode;
                            resource.succeeded();
                        }
                        Behavior::FinishTest if *index == 0 => {
                            s.heads[1].finished();
                            s.heads.pop();
                            s.modes.pop();
                            resource.succeeded();
                            s.done();
                        }
                        _ => resource.succeeded(),
                    }
                } else if s.behavior == Behavior::StallApply {
                    // Deliberately no reply or readback.
                } else if s.behavior == Behavior::FailApply {
                    resource.failed();
                } else {
                    let wanted = s.records[*index].settings[&0].1.unwrap();
                    let effective = if s.behavior == Behavior::Round {
                        1.0
                    } else {
                        wanted
                    };
                    // Readback can precede or follow succeeded; the client must handle both.
                    if s.behavior == Behavior::Round {
                        resource.succeeded();
                    }
                    s.heads[0].scale(effective);
                    if s.behavior == Behavior::ModeApply && *index == 1 {
                        s.modes[0].size(2560, 1440);
                    }
                    if s.behavior == Behavior::HotplugApply && *index == 1 {
                        s.add(client, dh, true);
                    }
                    s.done();
                    if s.behavior != Behavior::Round {
                        resource.succeeded();
                    }
                }
            }
            configuration::Request::Destroy => {}
            _ => panic!("unexpected config request"),
        }
    }
}
impl Dispatch<output::ZwlrOutputConfigurationHeadV1, (usize, usize)> for Fake {
    fn request(
        s: &mut Self,
        _: &Client,
        _: &output::ZwlrOutputConfigurationHeadV1,
        r: output::Request,
        (config, head): &(usize, usize),
        _: &DisplayHandle,
        _: &mut DataInit<'_, Self>,
    ) {
        let setting = s.records[*config].settings.get_mut(head).unwrap();
        match r {
            output::Request::SetScale { scale } => {
                assert!(setting.1.replace(scale).is_none());
            }
            output::Request::SetPosition { x, y } => {
                assert!(setting.2.replace((x, y)).is_none());
            }
            _ => panic!("client changed unrelated mode/transform/adaptive-sync"),
        }
    }
}
impl Dispatch<head::ZwlrOutputHeadV1, usize> for Fake {
    fn request(
        _: &mut Self,
        _: &Client,
        _: &head::ZwlrOutputHeadV1,
        r: head::Request,
        _: &usize,
        _: &DisplayHandle,
        _: &mut DataInit<'_, Self>,
    ) {
        assert!(matches!(r, head::Request::Release));
    }
}
impl Dispatch<mode::ZwlrOutputModeV1, ()> for Fake {
    fn request(
        _: &mut Self,
        _: &Client,
        _: &mode::ZwlrOutputModeV1,
        r: mode::Request,
        _: &(),
        _: &DisplayHandle,
        _: &mut DataInit<'_, Self>,
    ) {
        assert!(matches!(r, mode::Request::Release));
    }
}

struct Fixture {
    display: Display<Fake>,
    fake: Fake,
    stop: Arc<AtomicBool>,
    thread: Option<thread::JoinHandle<Result<(), &'static str>>>,
    ready: mpsc::Receiver<()>,
}
impl Fixture {
    fn new(behavior: Behavior, omit_done: bool, supported: bool) -> Self {
        let display = Display::new().unwrap();
        let mut dh = display.handle();
        if supported {
            dh.create_global::<Fake, manager::ZwlrOutputManagerV1, _>(4, ());
        }
        let (client, server) = UnixStream::pair().unwrap();
        dh.insert_client(server, Arc::new(())).unwrap();
        let conn = Connection::from_socket(client).unwrap();
        let stop = Arc::new(AtomicBool::new(false));
        let flag = stop.clone();
        let (tx, ready) = mpsc::channel();
        let thread = thread::spawn(move || {
            run(
                conn,
                Config::default(),
                &flag,
                &tx,
                Instant::now(),
                Duration::from_millis(400),
                Duration::from_millis(30),
            )
        });
        Self {
            display,
            fake: Fake {
                behavior,
                omit_done,
                serial: u32::MAX,
                ..Default::default()
            },
            stop,
            thread: Some(thread),
            ready,
        }
    }
    fn tick(&mut self) {
        self.display.dispatch_clients(&mut self.fake).unwrap();
        self.display.flush_clients().unwrap();
        thread::sleep(Duration::from_millis(1));
    }
    fn until(&mut self, condition: impl Fn(&Self) -> bool) {
        let end = Instant::now() + Duration::from_secs(2);
        while !condition(self) {
            assert!(
                Instant::now() < end,
                "fake server deadline; records={:?}",
                self.fake.records
            );
            self.tick();
        }
    }
    fn wait(&mut self, duration: Duration) {
        let end = Instant::now() + duration;
        while Instant::now() < end {
            self.tick();
        }
    }
    fn finish(&mut self) -> Result<(), &'static str> {
        self.stop.store(true, Ordering::Release);
        self.thread.take().unwrap().join().unwrap()
    }
}
impl Drop for Fixture {
    fn drop(&mut self) {
        if self.thread.is_some() {
            let _ = self.finish();
        }
    }
}

#[test]
fn coherent_test_apply_distinct_objects_identical_full_proposal() {
    let mut f = Fixture::new(Behavior::Success, true, true);
    f.until(|f| f.fake.manager.is_some());
    f.wait(Duration::from_millis(40));
    assert!(f.fake.records.is_empty());
    f.fake.done();
    f.until(|f| f.ready.try_recv().is_ok());
    assert_eq!(f.fake.records.len(), 2);
    let (a, b) = (&f.fake.records[0], &f.fake.records[1]);
    assert_eq!(a.action, Some("test"));
    assert_eq!(b.action, Some("apply"));
    assert_eq!(a.settings, b.settings);
    assert_eq!(a.serial, 0);
    assert_eq!(a.settings[&1], (false, None, None));
    f.wait(Duration::from_millis(70));
    assert_eq!(f.fake.records.len(), 2);
    assert!(f.finish().is_ok());
}
#[test]
fn failures_and_rounding_do_not_loop() {
    for (behavior, count) in [
        (Behavior::FailTest, 1),
        (Behavior::FailApply, 2),
        (Behavior::Round, 2),
    ] {
        let mut f = Fixture::new(behavior, false, true);
        f.until(|f| f.ready.try_recv().is_ok());
        f.fake.done();
        f.wait(Duration::from_millis(90));
        assert_eq!(f.fake.records.len(), count);
        // A genuine mode change clears suppression, even when the serial wraps.
        f.fake.modes[0].size(3200, 1800);
        f.fake.done();
        f.until(|f| f.fake.records.len() > count);
    }
}
#[test]
fn cancellation_waits_for_a_fresh_opaque_token_not_different_properties() {
    let mut f = Fixture::new(Behavior::CancelOnce, false, true);
    f.fake.serial = 100;
    f.until(|f| f.ready.try_recv().is_ok());
    assert_eq!(
        f.fake.records.iter().map(|r| r.action).collect::<Vec<_>>(),
        vec![Some("test"), Some("test"), Some("apply")]
    );
    assert_eq!(f.fake.records[0].serial, 101);
    assert_eq!(f.fake.records[1].serial, 1);
    let mut f = Fixture::new(Behavior::Cancel, false, true);
    f.until(|f| f.thread.as_ref().unwrap().is_finished());
    assert_eq!(
        f.thread.take().unwrap().join().unwrap(),
        Err("transaction deadline")
    );
    assert_eq!(f.fake.records.len(), 1);
}
#[test]
fn stale_test_and_finished_object_retest_before_apply() {
    for behavior in [Behavior::StaleTest, Behavior::FinishTest] {
        let mut f = Fixture::new(behavior, false, true);
        f.until(|f| f.ready.try_recv().is_ok());
        assert_eq!(
            f.fake.records.iter().map(|r| r.action).collect::<Vec<_>>(),
            vec![Some("test"), Some("test"), Some("apply")]
        );
        if behavior == Behavior::FinishTest {
            assert_eq!(f.fake.records[2].settings.len(), 1);
        }
    }
}
#[test]
fn external_mode_and_hotplug_during_settlement_are_not_swallowed() {
    for behavior in [Behavior::ModeApply, Behavior::HotplugApply] {
        let mut f = Fixture::new(behavior, false, true);
        f.until(|f| f.fake.records.len() >= 4);
        assert_eq!(f.fake.records[2].action, Some("test"));
        if behavior == Behavior::HotplugApply {
            assert_eq!(f.fake.records[2].settings.len(), 3);
        }
    }
}
#[test]
fn stalled_test_and_missing_done_expire_without_late_apply() {
    for omit_done in [false, true] {
        let mut f = Fixture::new(Behavior::Stall, omit_done, true);
        f.until(|f| f.thread.as_ref().unwrap().is_finished());
        assert_eq!(
            f.thread.take().unwrap().join().unwrap(),
            Err("transaction deadline")
        );
        assert!(f.fake.records.iter().all(|r| r.action == Some("test")));
    }
}
#[test]
fn unsupported_transport_loss_and_shutdown_are_bounded() {
    let mut f = Fixture::new(Behavior::Success, false, false);
    f.until(|f| f.thread.as_ref().unwrap().is_finished());
    assert_eq!(
        f.thread.take().unwrap().join().unwrap(),
        Err("output management unsupported")
    );
    let (client, server) = UnixStream::pair().unwrap();
    drop(server);
    let (ready, _) = mpsc::channel();
    assert!(
        run(
            Connection::from_socket(client).unwrap(),
            Config::default(),
            &AtomicBool::new(false),
            &ready,
            Instant::now(),
            BUDGET,
            DEBOUNCE
        )
        .is_err()
    );
    let mut f = Fixture::new(Behavior::Stall, false, true);
    f.until(|f| !f.fake.records.is_empty());
    let now = Instant::now();
    assert!(f.finish().is_ok());
    assert!(now.elapsed() < SHUTDOWN);
}
#[test]
fn hotplug_bursts_are_debounced() {
    let mut f = Fixture::new(Behavior::Success, false, true);
    f.until(|f| f.ready.try_recv().is_ok());
    for width in [3000, 2800, 2560] {
        f.fake.modes[0].size(width, 1440);
        f.fake.done();
        f.wait(Duration::from_millis(8));
        assert_eq!(f.fake.records.len(), 2);
    }
    f.until(|f| f.fake.records.len() >= 4);
    assert_eq!(f.fake.records.len(), 4);
}
#[test]
fn pending_changes_and_finished_modes_invalidate_before_done() {
    for behavior in [Behavior::PartialTest, Behavior::FinishModeTest] {
        let mut f = Fixture::new(behavior, false, true);
        f.until(|f| !f.fake.records.is_empty());
        f.wait(Duration::from_millis(50));
        assert_eq!(
            f.fake.records.len(),
            1,
            "must not apply a stale tested snapshot"
        );
        f.fake.done();
        f.until(|f| f.ready.try_recv().is_ok());
        assert_eq!(
            f.fake.records.iter().map(|r| r.action).collect::<Vec<_>>(),
            vec![Some("test"), Some("test"), Some("apply")]
        );
    }
}
#[test]
fn later_transaction_and_incomplete_hotplug_have_deadlines() {
    for partial in [false, true] {
        let mut f = Fixture::new(Behavior::Success, false, true);
        f.until(|f| f.ready.try_recv().is_ok());
        f.fake.behavior = Behavior::StallApply;
        f.fake.modes[0].size(3200, 1800);
        if !partial {
            f.fake.done();
        }
        f.until(|f| f.thread.as_ref().unwrap().is_finished());
        assert!(f.thread.take().unwrap().join().unwrap().is_err());
        assert_eq!(f.fake.records.len(), if partial { 2 } else { 4 });
    }
}
#[test]
fn manager_finished_disables_worker_without_more_requests() {
    let mut f = Fixture::new(Behavior::Success, false, true);
    f.until(|f| f.ready.try_recv().is_ok());
    f.fake.manager.as_ref().unwrap().finished();
    f.until(|f| f.thread.as_ref().unwrap().is_finished());
    assert_eq!(
        f.thread.take().unwrap().join().unwrap(),
        Err("output manager finished")
    );
    assert_eq!(f.fake.records.len(), 2);
}
#[test]
fn startup_budget_and_disabled_setup_are_bounded() {
    let started = Instant::now();
    let worker = spawn(started, || Ok(None));
    assert!(started.elapsed() < Duration::from_millis(250));
    drop(worker);
    let (client, _server) = UnixStream::pair().unwrap();
    let started = Instant::now();
    let worker = spawn(started, move || {
        Ok(Some((
            Connection::from_socket(client).unwrap(),
            Config::default(),
        )))
    });
    assert!(started.elapsed() >= BUDGET);
    assert!(started.elapsed() < BUDGET + SHUTDOWN);
    let stopped = Instant::now();
    drop(worker);
    assert!(stopped.elapsed() < SHUTDOWN);
}
#[test]
fn environment_child() {
    let Some(root) = std::env::var_os("WAYLIGHT_PRIVATE_DISPLAY_TEST") else {
        return;
    };
    let root = PathBuf::from(root);
    assert_eq!(
        std::env::var_os("XDG_RUNTIME_DIR"),
        Some(root.clone().into_os_string())
    );
    assert_eq!(
        std::env::var_os("WAYLAND_DISPLAY"),
        Some(root.join("socket").into_os_string())
    );
    assert_eq!(std::env::var("WAYLIGHT_SKIP_SYSTEM_CONFIG").unwrap(), "1");
    let worker = start();
    drop(worker);
    // WAYLAND_SOCKET points at a different private stream on stdin. It must
    // remain open and unread: native management owns a fresh named connection.
    use std::io::Read;
    let mut marker = [0; 1];
    std::io::stdin().read_exact(&mut marker).unwrap();
    assert_eq!(marker, [42]);
    assert_eq!(std::env::var("WAYLAND_SOCKET").unwrap(), "0");
}
#[test]
fn environment_connection_ignores_inherited_wayland_socket() {
    use std::{
        io::Write,
        os::fd::OwnedFd,
        process::{Command, Stdio},
    };
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("socket");
    let listener = std::os::unix::net::UnixListener::bind(&path).unwrap();
    listener.set_nonblocking(true).unwrap();
    let (inherited, mut other) = UnixStream::pair().unwrap();
    other.write_all(&[42]).unwrap();
    let mut display = Display::<Fake>::new().unwrap();
    let mut dh = display.handle();
    dh.create_global::<Fake, manager::ZwlrOutputManagerV1, _>(4, ());
    let mut fake = Fake::default();
    let mut child = Command::new(std::env::current_exe().unwrap())
        .args([
            "--exact",
            "display::worker::tests::environment_child",
            "--nocapture",
        ])
        .env_clear()
        .env("WAYLIGHT_PRIVATE_DISPLAY_TEST", dir.path())
        .env("XDG_RUNTIME_DIR", dir.path())
        .env("WAYLAND_DISPLAY", &path)
        .env("HOME", dir.path())
        .env("WAYLIGHT_SKIP_SYSTEM_CONFIG", "1")
        .env("WAYLAND_SOCKET", "0")
        .stdin(Stdio::from(OwnedFd::from(inherited)))
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .unwrap();
    let end = Instant::now() + Duration::from_secs(5);
    let mut accepted = false;
    loop {
        if let Some(status) = child.try_wait().unwrap() {
            assert!(status.success());
            break;
        }
        if Instant::now() >= end {
            child.kill().unwrap();
            let _ = child.wait();
            panic!("private child deadline");
        }
        match listener.accept() {
            Ok((stream, _)) => {
                assert!(!accepted);
                accepted = true;
                dh.insert_client(stream, Arc::new(())).unwrap();
            }
            Err(e) if e.kind() == io::ErrorKind::WouldBlock => {}
            Err(e) => panic!("{e}"),
        }
        display.dispatch_clients(&mut fake).unwrap();
        display.flush_clients().unwrap();
        thread::sleep(Duration::from_millis(1));
    }
    assert!(accepted);
    assert_eq!(fake.records.len(), 2);
}
#[test]
fn socket_path_does_not_need_or_consume_an_inherited_fd() {
    assert_eq!(
        socket_path(Some(OsStr::new("private")), Some(OsStr::new("/run/test"))),
        Some("/run/test/private".into())
    );
    assert_eq!(
        socket_path(Some(OsStr::new("/private/socket")), None),
        Some("/private/socket".into())
    );
    assert!(socket_path(None, None).is_none());
    assert!(socket_path(None, Some(OsStr::new("relative"))).is_none());
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("display");
    let listener = std::os::unix::net::UnixListener::bind(&path).unwrap();
    let _connection = connect(&path).unwrap();
    assert!(listener.accept().is_ok());
}
