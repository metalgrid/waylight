//! Pending protocol state is never a policy input: publish only on manager.done.
use super::policy::{Head, Mode, Setting};
use std::{
    collections::{HashMap, VecDeque},
    time::Instant,
};
use wayland_client::{
    Connection, Dispatch, Proxy, QueueHandle, WEnum,
    backend::ObjectId,
    protocol::{wl_callback, wl_registry},
};
use wayland_protocols_wlr::output_management::v1::client::{
    zwlr_output_configuration_head_v1 as configuration_head,
    zwlr_output_configuration_v1 as configuration, zwlr_output_head_v1 as head,
    zwlr_output_manager_v1 as manager, zwlr_output_mode_v1 as mode,
};

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Snapshot {
    pub serial: u32,
    pub revision: u64,
    pub heads: Vec<Head>,
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Outcome {
    Succeeded,
    Failed,
    Cancelled,
}

#[derive(Default)]
pub struct State {
    pub manager: Option<manager::ZwlrOutputManagerV1>,
    global: Option<u32>,
    heads: Vec<(head::ZwlrOutputHeadV1, Head)>,
    modes: HashMap<ObjectId, (u64, u64)>,
    next_id: u64,
    pub revision: u64,
    pub dirty: bool,
    pub snapshot: Option<Snapshot>,
    pub changed_at: Option<Instant>,
    pub stopped: bool,
    pub syncs: VecDeque<u64>,
    pub replies: VecDeque<(configuration::ZwlrOutputConfigurationV1, Outcome)>,
}

impl State {
    fn id(&mut self) -> u64 {
        self.next_id += 1;
        self.next_id
    }
    fn changed(&mut self) {
        self.revision += 1;
        self.dirty = true;
    }
    pub fn valid(&self, snapshot: &Snapshot) -> bool {
        !self.stopped && !self.dirty && self.revision == snapshot.revision
    }
    pub fn configure(
        &self,
        snapshot: &Snapshot,
        proposal: &[Setting],
        qh: &QueueHandle<Self>,
    ) -> Option<configuration::ZwlrOutputConfigurationV1> {
        if !self.valid(snapshot) || proposal.len() != self.heads.len() {
            return None;
        }
        // Identity is a lifetime token, never a recycled protocol numeric ID.
        // Check every head before creation: a mismatch must not panic the
        // worker or leave a half-built configuration object behind.
        if self
            .heads
            .iter()
            .zip(proposal)
            .any(|((_, h), setting)| h.id != setting.id)
        {
            return None;
        }
        let config = self
            .manager
            .as_ref()?
            .create_configuration(snapshot.serial, qh, ());
        for ((proxy, _), setting) in self.heads.iter().zip(proposal) {
            if !setting.enabled {
                config.disable_head(proxy);
                continue;
            }
            let output = config.enable_head(proxy, qh, ());
            // wlroots seeds every configuration head from current state. Do not
            // set mode/transform/adaptive_sync: those settings are not ours.
            output.set_scale(super::policy::scale(setting.scale));
            output.set_position(setting.position.0, setting.position.1);
        }
        Some(config)
    }
}

impl Dispatch<wl_registry::WlRegistry, ()> for State {
    fn event(
        s: &mut Self,
        registry: &wl_registry::WlRegistry,
        event: wl_registry::Event,
        _: &(),
        _: &Connection,
        qh: &QueueHandle<Self>,
    ) {
        match event {
            wl_registry::Event::Global {
                name,
                interface,
                version,
            } if interface == "zwlr_output_manager_v1" && s.manager.is_none() => {
                s.manager = Some(registry.bind(name, version.min(4), qh, ()));
                s.global = Some(name);
                eprintln!("display: output management v{} available", version.min(4));
            }
            wl_registry::Event::GlobalRemove { name } if Some(name) == s.global => {
                s.stopped = true;
                s.changed();
            }
            _ => {}
        }
    }
}
impl Dispatch<manager::ZwlrOutputManagerV1, ()> for State {
    fn event(
        s: &mut Self,
        _: &manager::ZwlrOutputManagerV1,
        event: manager::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        match event {
            manager::Event::Head { head } => {
                let id = s.id();
                s.heads.push((
                    head,
                    Head {
                        id,
                        ..Default::default()
                    },
                ));
                s.changed();
            }
            manager::Event::Done { serial } => {
                s.revision += 1;
                s.snapshot = Some(Snapshot {
                    serial,
                    revision: s.revision,
                    heads: s.heads.iter().map(|(_, h)| h.clone()).collect(),
                });
                s.dirty = false;
                s.changed_at = Some(Instant::now());
            }
            manager::Event::Finished => {
                s.stopped = true;
                s.manager = None;
                s.changed();
            }
            _ => {}
        }
    }
    wayland_client::event_created_child!(State, manager::ZwlrOutputManagerV1, [0 => (head::ZwlrOutputHeadV1, ())]);
}
impl Dispatch<head::ZwlrOutputHeadV1, ()> for State {
    fn event(
        s: &mut Self,
        proxy: &head::ZwlrOutputHeadV1,
        event: head::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        let Some(index) = s.heads.iter().position(|(p, _)| p == proxy) else {
            return;
        };
        s.changed();
        if let head::Event::Mode { mode } = event {
            let id = s.id();
            let h = &mut s.heads[index].1;
            s.modes.insert(mode.id(), (h.id, id));
            h.modes.push(Mode {
                id,
                ..Default::default()
            });
            return;
        }
        let h = &mut s.heads[index].1;
        match event {
            head::Event::Name { name } => h.name = name,
            head::Event::Make { make } => h.make = make,
            head::Event::Model { model } => h.model = model,
            head::Event::SerialNumber { serial_number } => h.serial = serial_number,
            head::Event::PhysicalSize { width, height } => h.mm = (width, height),
            head::Event::Enabled { enabled } => h.enabled = enabled != 0,
            head::Event::CurrentMode { mode } => {
                h.current = s.modes.get(&mode.id()).map(|(_, id)| *id)
            }
            head::Event::Position { x, y } => h.position = (x, y),
            head::Event::Transform { transform } => {
                h.transform = match transform {
                    WEnum::Value(v) => v as u32,
                    WEnum::Unknown(v) => v,
                }
            }
            head::Event::Scale { scale } => h.scale = super::policy::wire(scale),
            head::Event::AdaptiveSync { state } => {
                h.adaptive_sync = Some(match state {
                    WEnum::Value(v) => v as u32,
                    WEnum::Unknown(v) => v,
                })
            }
            head::Event::Finished => {
                let id = h.id;
                s.heads.remove(index);
                s.modes.retain(|_, (owner, _)| *owner != id);
                if proxy.version() >= 3 {
                    proxy.release();
                }
            }
            _ => {}
        }
    }
    wayland_client::event_created_child!(State, head::ZwlrOutputHeadV1, [3 => (mode::ZwlrOutputModeV1, ())]);
}
impl Dispatch<mode::ZwlrOutputModeV1, ()> for State {
    fn event(
        s: &mut Self,
        proxy: &mode::ZwlrOutputModeV1,
        event: mode::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        let Some(&(owner, id)) = s.modes.get(&proxy.id()) else {
            if matches!(event, mode::Event::Finished) && proxy.version() >= 3 {
                proxy.release();
            }
            return;
        };
        s.changed();
        let Some((_, h)) = s.heads.iter_mut().find(|(_, h)| h.id == owner) else {
            return;
        };
        let Some(m) = h.modes.iter_mut().find(|m| m.id == id) else {
            return;
        };
        match event {
            mode::Event::Size { width, height } => m.size = (width, height),
            mode::Event::Refresh { refresh } => m.refresh = refresh,
            mode::Event::Preferred => m.preferred = true,
            mode::Event::Finished => {
                h.modes.retain(|m| m.id != id);
                if h.current == Some(id) {
                    h.current = None;
                }
                s.modes.remove(&proxy.id());
                if proxy.version() >= 3 {
                    proxy.release();
                }
            }
            _ => {}
        }
    }
}
impl Dispatch<configuration::ZwlrOutputConfigurationV1, ()> for State {
    fn event(
        s: &mut Self,
        proxy: &configuration::ZwlrOutputConfigurationV1,
        event: configuration::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        let outcome = match event {
            configuration::Event::Succeeded => Outcome::Succeeded,
            configuration::Event::Failed => Outcome::Failed,
            configuration::Event::Cancelled => Outcome::Cancelled,
            _ => return,
        };
        s.replies.push_back((proxy.clone(), outcome));
    }
}
impl Dispatch<wl_callback::WlCallback, u64> for State {
    fn event(
        s: &mut Self,
        _: &wl_callback::WlCallback,
        _: wl_callback::Event,
        token: &u64,
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
        s.syncs.push_back(*token);
    }
}
wayland_client::delegate_noop!(State: configuration_head::ZwlrOutputConfigurationHeadV1);
