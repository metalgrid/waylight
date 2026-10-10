use super::config::Config;

/// Canonical 24.8 wire representation; all comparisons use this, never decimals.
pub fn wire(scale: f64) -> i32 {
    (scale * 256.0).round() as i32
}
pub fn scale(wire: i32) -> f64 {
    f64::from(wire) / 256.0
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Mode {
    pub id: u64,
    pub size: (i32, i32),
    pub refresh: i32,
    pub preferred: bool,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Head {
    pub id: u64,
    pub name: String,
    pub make: String,
    pub model: String,
    pub serial: String,
    pub mm: (i32, i32),
    pub enabled: bool,
    pub modes: Vec<Mode>,
    pub current: Option<u64>,
    pub position: (i32, i32),
    pub transform: u32,
    pub scale: i32,
    pub adaptive_sync: Option<u32>,
}

impl Head {
    pub fn current_mode(&self) -> Option<&Mode> {
        self.modes.iter().find(|m| Some(m.id) == self.current)
    }
}

#[derive(Clone, Debug)]
pub struct Decision {
    pub scale: i32,
    pub source: &'static str,
    pub pixels: Option<(i32, i32)>,
    pub ppi: Option<f64>,
}

pub fn decide(c: &Config, h: &Head) -> Decision {
    let mode = h
        .current_mode()
        .or_else(|| h.modes.iter().find(|m| m.preferred));
    let pixels = mode.map(|m| m.size);
    let ppi = pixels.and_then(|(w, height)| {
        let (mw, mh) = (f64::from(h.mm.0), f64::from(h.mm.1));
        if w <= 0
            || height <= 0
            || !(c.min_mm..=c.max_mm).contains(&mw)
            || !(c.min_mm..=c.max_mm).contains(&mh)
        {
            return None;
        }
        let (x, y) = (f64::from(w) * 25.4 / mw, f64::from(height) * 25.4 / mh);
        if !(c.min_ppi..=c.max_ppi).contains(&x) || !(c.min_ppi..=c.max_ppi).contains(&y) {
            return None;
        }
        Some(f64::from(w).hypot(f64::from(height)) * 25.4 / mw.hypot(mh))
    });
    let exact = c.overrides.iter().find(|r| {
        r.connector.is_none()
            && r.make.as_deref() == Some(&h.make)
            && r.model.as_deref() == Some(&h.model)
            && r.serial.as_deref() == Some(&h.serial)
    });
    let connector = c
        .overrides
        .iter()
        .find(|r| r.connector.as_deref() == Some(&h.name));
    let (requested, source) = if let Some(rule) = exact.or(connector) {
        (rule.scale, "override")
    } else if let Some(ppi) = ppi {
        (
            ((ppi / c.reference_ppi / c.increment).round() * c.increment)
                .clamp(c.min_scale, c.max_scale),
            "density",
        )
    } else if h.scale > 0 && h.scale != 256 {
        (scale(h.scale), "preserved")
    } else {
        (c.fallback, "fallback")
    };
    Decision {
        scale: wire(requested),
        source,
        pixels,
        ppi,
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Setting {
    pub id: u64,
    pub enabled: bool,
    pub scale: i32,
    pub position: (i32, i32),
}

fn size(h: &Head, scale: i32) -> Option<(i32, i32)> {
    let (mut w, mut height) = h.current_mode()?.size;
    if w <= 0 || height <= 0 || scale <= 0 || h.transform > 7 {
        return None;
    }
    if h.transform % 2 == 1 {
        std::mem::swap(&mut w, &mut height);
    }
    // Match wlroots' wlr_output_effective_resolution: truncate the transformed
    // pixel size divided by scale. Ceil would misclassify adjacent fractional
    // outputs as already overlapping and bypass the new-overlap guard.
    let logical = |n| {
        let value = i32::try_from(i64::from(n) * 256 / i64::from(scale)).ok()?;
        (value > 0).then_some(value)
    };
    Some((logical(w)?, logical(height)?))
}

fn rectangle(position: (i32, i32), size: (i32, i32)) -> Option<(i32, i32, i32, i32)> {
    Some((
        position.0,
        position.1,
        position.0.checked_add(size.0)?,
        position.1.checked_add(size.1)?,
    ))
}
fn overlaps(a: (i32, i32, i32, i32), b: (i32, i32, i32, i32)) -> bool {
    a.0 < b.2 && b.0 < a.2 && a.1 < b.3 && b.1 < a.3
}

/// Preserve arbitrary placement. Only a complete, contiguous, aligned row or
/// column is unambiguous enough to reflow; never move a mirror or invent a mode.
pub fn propose(c: &Config, heads: &[Head]) -> Result<Vec<Setting>, &'static str> {
    let mut result: Vec<_> = heads
        .iter()
        .map(|h| Setting {
            id: h.id,
            enabled: h.enabled,
            scale: if h.enabled {
                decide(c, h).scale
            } else {
                h.scale
            },
            position: h.position,
        })
        .collect();
    if !heads
        .iter()
        .zip(&result)
        .any(|(h, s)| h.enabled && h.scale != s.scale)
    {
        return Ok(result);
    }
    let active: Vec<_> = heads
        .iter()
        .enumerate()
        .filter(|(_, h)| h.enabled)
        .map(|(i, _)| i)
        .collect();
    let mut before = Vec::new();
    let mut after = Vec::new();
    for &i in &active {
        before.push(size(&heads[i], heads[i].scale).ok_or("unknown current logical dimensions")?);
        after.push(size(&heads[i], result[i].scale).ok_or("invalid proposed logical dimensions")?);
    }
    for axis in [0, 1] {
        let coord = |p: (i32, i32)| if axis == 0 { p.0 } else { p.1 };
        let cross = |p: (i32, i32)| if axis == 0 { p.1 } else { p.0 };
        let mut order: Vec<_> = (0..active.len()).collect();
        order.sort_by_key(|&j| coord(heads[active[j]].position));
        let contiguous = order.len() > 1
            && order.windows(2).all(|pair| {
                let (a, b) = (pair[0], pair[1]);
                cross(heads[active[a]].position) == cross(heads[active[b]].position)
                    && coord(heads[active[a]].position).checked_add(coord(before[a]))
                        == Some(coord(heads[active[b]].position))
            });
        if contiguous {
            for pair in order.windows(2) {
                let (a, b) = (pair[0], pair[1]);
                let next = coord(result[active[a]].position)
                    .checked_add(coord(after[a]))
                    .ok_or("layout coordinate overflow")?;
                if axis == 0 {
                    result[active[b]].position.0 = next;
                } else {
                    result[active[b]].position.1 = next;
                }
            }
            break;
        }
    }
    for (a, &i) in active.iter().enumerate() {
        let old_a = rectangle(heads[i].position, before[a]).ok_or("layout coordinate overflow")?;
        let new_a = rectangle(result[i].position, after[a]).ok_or("layout coordinate overflow")?;
        for (b, &j) in active.iter().enumerate().skip(a + 1) {
            let old_b =
                rectangle(heads[j].position, before[b]).ok_or("layout coordinate overflow")?;
            let new_b =
                rectangle(result[j].position, after[b]).ok_or("layout coordinate overflow")?;
            if !overlaps(old_a, old_b) && overlaps(new_a, new_b) {
                return Err("ambiguous layout would introduce overlap");
            }
        }
    }
    Ok(result)
}

#[cfg(test)]
mod tests {
    use super::*;
    fn head() -> Head {
        Head {
            id: 1,
            name: "DP-1".into(),
            make: "A".into(),
            model: "B".into(),
            serial: "C".into(),
            mm: (600, 340),
            enabled: true,
            current: Some(1),
            scale: 256,
            modes: vec![Mode {
                id: 1,
                size: (3840, 2160),
                ..Default::default()
            }],
            ..Default::default()
        }
    }
    #[test]
    fn density_bounds_fallback_and_wire() {
        let c = Config::default();
        let mut h = head();
        assert_eq!(decide(&c, &h).scale, wire(1.48));
        h.mm = (0, 0);
        assert_eq!(decide(&c, &h).source, "fallback");
        h.scale = wire(1.75);
        assert_eq!(decide(&c, &h).scale, h.scale);
        h.scale = wire(4.0);
        assert_eq!(decide(&c, &h).scale, h.scale);
        h.scale = 0;
        assert_eq!(decide(&c, &h).scale, 256);
        h.mm = (10, 10);
        assert!(decide(&c, &h).ppi.is_none());
        h.mm = (3000, 3000);
        assert!(decide(&c, &h).ppi.is_none());
        h.mm = (200, 113);
        assert_eq!(decide(&c, &h).scale, 768);
        assert_eq!(wire(scale(wire(1.48))), wire(1.48));
    }
    #[test]
    fn overrides_precede_density_and_preferred_is_estimation_only() {
        let c=Config::parse(br#"{"overrides":[{"connector":"DP-1","scale":1.2},{"make":"A","model":"B","serial":"C","scale":2}]}"#).unwrap();
        let mut h = head();
        assert_eq!(decide(&c, &h).scale, 512);
        h.serial = "other".into();
        assert_eq!(decide(&c, &h).scale, wire(1.2));
        h.current = None;
        h.modes[0].preferred = true;
        assert_eq!(decide(&Config::default(), &h).source, "density");
        assert!(propose(&Config::default(), &[h]).is_err());
    }
    #[test]
    fn row_column_negative_anchor_and_disabled() {
        let c = Config {
            fallback: 2.0,
            ..Config::default()
        };
        let mut a = head();
        a.mm = (0, 0);
        a.position = (-3840, -100);
        let mut b = a.clone();
        b.id = 2;
        b.position = (0, -100);
        let mut off = Head {
            id: 3,
            ..Default::default()
        };
        off.position = (-999, 88);
        let p = propose(&c, &[a.clone(), b.clone(), off.clone()]).unwrap();
        assert_eq!(p[0].position, (-3840, -100));
        assert_eq!(p[1].position, (-1920, -100));
        assert!(!p[2].enabled);
        assert_eq!(p[2].position, off.position);
        a.transform = 1;
        b.transform = 1;
        b.position = (-3840, 3740);
        let p = propose(&c, &[a, b]).unwrap();
        assert_eq!(p[1].position, (-3840, 1820));
    }
    #[test]
    fn fractional_rows_use_wlroots_logical_dimensions() {
        let c = Config::parse(br#"{"overrides":[{"connector":"DP-1","scale":1.0}]}"#).unwrap();
        let mut a = head();
        a.scale = wire(1.48);
        let mut b = a.clone();
        b.id = 2;
        b.position = (2593, 0);
        assert_eq!(size(&a, a.scale), Some((2593, 1458)));
        let p = propose(&c, &[a.clone(), b.clone()]).unwrap();
        assert_eq!(p[1].position, (3840, 0));
        b.position.1 = 10;
        assert!(propose(&c, &[a, b]).is_err());
    }
    #[test]
    fn mirrors_gaps_ambiguous_overlap_and_overflow() {
        let c = Config {
            fallback: 0.5,
            min_scale: 0.5,
            ..Config::default()
        };
        let mut a = head();
        a.mm = (0, 0);
        let mut b = a.clone();
        b.id = 2;
        assert_eq!(
            propose(&c, &[a.clone(), b.clone()]).unwrap()[1].position,
            (0, 0)
        );
        b.position = (4000, 100);
        assert!(propose(&c, &[a.clone(), b.clone()]).is_err());
        b.position = (10000, 100);
        assert_eq!(
            propose(&c, &[a.clone(), b]).unwrap()[1].position,
            (10000, 100)
        );
        a.position = (i32::MAX, 0);
        assert!(propose(&c, &[a]).is_err());
    }
}
