use serde::Deserialize;
use std::{ffi::OsStr, fs::OpenOptions, io::Read, os::unix::fs::OpenOptionsExt, path::PathBuf};

#[derive(Clone, Debug, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Config {
    pub enabled: bool,
    pub reference_ppi: f64,
    pub min_scale: f64,
    pub max_scale: f64,
    pub increment: f64,
    pub fallback: f64,
    pub min_mm: f64,
    pub max_mm: f64,
    pub min_ppi: f64,
    pub max_ppi: f64,
    pub overrides: Vec<Override>,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            enabled: true,
            reference_ppi: 110.0,
            min_scale: 1.0,
            max_scale: 3.0,
            increment: 0.01,
            fallback: 1.0,
            min_mm: 50.0,
            max_mm: 3000.0,
            min_ppi: 50.0,
            max_ppi: 500.0,
            overrides: Vec::new(),
        }
    }
}

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Override {
    pub connector: Option<String>,
    pub make: Option<String>,
    pub model: Option<String>,
    pub serial: Option<String>,
    pub scale: f64,
}

fn text(s: &str) -> bool {
    !s.is_empty() && s.len() <= 256 && !s.chars().any(char::is_control)
}

impl Config {
    pub fn parse(bytes: &[u8]) -> Result<Self, &'static str> {
        let c: Self = serde_json::from_slice(bytes).map_err(|_| "invalid display.json schema")?;
        let positive = [
            c.reference_ppi,
            c.min_scale,
            c.max_scale,
            c.increment,
            c.fallback,
            c.min_mm,
            c.max_mm,
            c.min_ppi,
            c.max_ppi,
        ];
        if positive.iter().any(|v| !v.is_finite() || *v <= 0.0)
            || c.min_scale < 1.0 / 256.0
            || c.max_scale > 128.0
            || c.min_scale > c.max_scale
            || c.increment < 1.0 / 256.0
            || c.increment > c.max_scale
            || !(c.min_scale..=c.max_scale).contains(&c.fallback)
            || c.min_mm > c.max_mm
            || c.min_ppi > c.max_ppi
            || c.overrides.len() > 128
        {
            return Err("invalid display.json bounds");
        }
        for rule in &c.overrides {
            let tuple = [&rule.make, &rule.model, &rule.serial];
            let selector = match &rule.connector {
                Some(name) => text(name) && tuple.iter().all(|s| s.is_none()),
                None => tuple.iter().all(|s| s.as_deref().is_some_and(text)),
            };
            if !selector
                || !rule.scale.is_finite()
                || !(c.min_scale..=c.max_scale).contains(&rule.scale)
            {
                return Err("invalid display.json override");
            }
        }
        Ok(c)
    }
}

pub fn paths(xdg: Option<&OsStr>, home: Option<&OsStr>, skip_system: bool) -> Vec<PathBuf> {
    let mut paths = Vec::new();
    if let Some(base) = crate::backend::user_config_base(xdg, home) {
        paths.push(base.join("waylight/display.json"));
    }
    if !skip_system {
        paths.push("/etc/waylight/display.json".into());
    }
    paths
}

/// First readable regular file wins, even when invalid. NONBLOCK prevents a
/// FIFO masquerading as configuration from delaying login before fstat.
pub fn load(paths: &[PathBuf]) -> Config {
    for path in paths {
        let Ok(file) = OpenOptions::new()
            .read(true)
            .custom_flags(rustix::fs::OFlags::NONBLOCK.bits() as i32)
            .open(path)
        else {
            continue;
        };
        let Ok(meta) = file.metadata() else { continue };
        if !meta.is_file() {
            continue;
        }
        let mut bytes = Vec::new();
        if meta.len() > 65536
            || file.take(65537).read_to_end(&mut bytes).is_err()
            || bytes.len() > 65536
        {
            eprintln!("display: unreadable or oversized configuration; using defaults");
            return Config::default();
        }
        return Config::parse(&bytes).unwrap_or_else(|error| {
            eprintln!("display: {error}; using defaults");
            Config::default()
        });
    }
    Config::default()
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn validates_bounds_and_exact_selectors() {
        assert_eq!(Config::parse(b"{}").unwrap().reference_ppi, 110.0);
        for json in [
            r#"{"min_scale":0}"#,
            r#"{"increment":0}"#,
            r#"{"fallback":4}"#,
            r#"{"min_mm":4000}"#,
            r#"{"min_ppi":600}"#,
            r#"{"unknown":true}"#,
            r#"{"overrides":[{"make":"X","scale":2}]}"#,
            r#"{"overrides":[{"connector":"","scale":2}]}"#,
            r#"{"overrides":[{"connector":"DP-1","make":"X","model":"Y","serial":"Z","scale":2}]}"#,
        ] {
            assert!(Config::parse(json.as_bytes()).is_err(), "{json}");
        }
        assert!(
            Config::parse(br#"{"overrides":[{"make":"X","model":"Y","serial":"Z","scale":2}]}"#)
                .is_ok()
        );
    }
    #[test]
    fn ordered_bounded_regular_reads() {
        let dir = tempfile::tempdir().unwrap();
        let a = dir.path().join("a");
        let b = dir.path().join("b");
        let paths = [a.clone(), b.clone()];
        std::fs::write(&b, r#"{"enabled":false}"#).unwrap();
        assert!(!load(&paths).enabled);
        std::fs::write(&a, "invalid").unwrap();
        assert!(load(&paths).enabled);
        std::fs::write(&a, vec![b' '; 65537]).unwrap();
        assert!(load(&paths).enabled);
        std::fs::remove_file(&a).unwrap();
        rustix::fs::mknodat(
            rustix::fs::CWD,
            &a,
            rustix::fs::FileType::Fifo,
            rustix::fs::Mode::RUSR,
            0,
        )
        .unwrap();
        assert!(!load(&paths).enabled);
    }
    #[test]
    fn search_order_and_isolation() {
        assert_eq!(
            paths(Some(OsStr::new("/cfg")), None, false),
            vec![
                PathBuf::from("/cfg/waylight/display.json"),
                PathBuf::from("/etc/waylight/display.json")
            ]
        );
        assert_eq!(
            paths(Some(OsStr::new("")), Some(OsStr::new("/home/u")), true),
            vec![PathBuf::from("/home/u/.config/waylight/display.json")]
        );
        assert!(paths(None, None, true).is_empty());
    }
}
