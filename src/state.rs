use crate::{accounts::valid_username, sessions::valid_id};
use rustix::fs::{AtFlags, Mode, OFlags, Stat, open, openat, renameat, statat, unlinkat};
use std::{
    fs::File,
    io::{self, Read, Write},
    os::fd::OwnedFd,
    path::{Component, Path},
};

fn denied() -> io::Error {
    io::Error::other("unsafe state path or file")
}
fn directory(path: &Path) -> io::Result<OwnedFd> {
    if !path.is_absolute() {
        return Err(denied());
    }
    let uid = rustix::process::geteuid().as_raw();
    let mut fd = open(
        "/",
        OFlags::RDONLY | OFlags::DIRECTORY | OFlags::CLOEXEC,
        Mode::empty(),
    )?;
    for part in path.components() {
        match part {
            Component::RootDir => continue,
            Component::Normal(name) => {
                fd = openat(
                    &fd,
                    name,
                    OFlags::RDONLY | OFlags::DIRECTORY | OFlags::NOFOLLOW | OFlags::CLOEXEC,
                    Mode::empty(),
                )?;
                let stat = rustix::fs::fstat(&fd)?;
                // A root-owned sticky ancestor (e.g. /tmp) cannot replace our
                // private directory. The final directory must still be 0700.
                if (stat.st_uid != 0 && stat.st_uid != uid)
                    || (stat.st_mode & 0o022 != 0
                        && !(stat.st_uid == 0 && stat.st_mode & 0o1000 != 0))
                {
                    return Err(denied());
                }
            }
            _ => return Err(denied()),
        }
    }
    let stat = rustix::fs::fstat(&fd)?;
    if stat.st_uid != uid || stat.st_mode & 0o777 != 0o700 {
        return Err(denied());
    }
    Ok(fd)
}
fn safe_file(s: &Stat) -> bool {
    s.st_uid == rustix::process::geteuid().as_raw()
        && s.st_mode & 0o170777 == 0o100600
        && s.st_nlink == 1
}
fn check_file(fd: &OwnedFd, name: &str) -> io::Result<()> {
    match statat(fd, name, AtFlags::SYMLINK_NOFOLLOW) {
        Ok(s) if safe_file(&s) => Ok(()),
        Err(rustix::io::Errno::NOENT) => Ok(()),
        _ => Err(denied()),
    }
}
pub fn load(path: &Path) -> io::Result<String> {
    load_value(path, "session", valid_id)
}
pub fn load_username(path: &Path) -> io::Result<String> {
    load_value(path, "username", valid_username)
}
fn load_value(path: &Path, name: &str, valid: fn(&str) -> bool) -> io::Result<String> {
    let dir = directory(path)?;
    check_file(&dir, name)?;
    let file = openat(
        &dir,
        name,
        OFlags::RDONLY | OFlags::NOFOLLOW | OFlags::CLOEXEC | OFlags::NONBLOCK,
        Mode::empty(),
    )?;
    if !safe_file(&rustix::fs::fstat(&file)?) {
        return Err(denied());
    }
    let mut id = String::new();
    // Read one byte beyond the largest valid value; never accept a truncated prefix.
    File::from(file).take(257).read_to_string(&mut id)?;
    if !valid(&id) {
        return Err(denied());
    }
    Ok(id)
}
pub fn save(path: &Path, id: &str) -> io::Result<()> {
    save_value(path, "session", id, valid_id)
}
pub fn save_username(path: &Path, username: &str) -> io::Result<()> {
    save_value(path, "username", username, valid_username)
}
fn save_value(path: &Path, target: &str, id: &str, valid: fn(&str) -> bool) -> io::Result<()> {
    if !valid(id) {
        return Err(denied());
    }
    let dir = directory(path)?;
    check_file(&dir, target)?;
    let name = format!(".{target}-{}", std::process::id());
    let fd = openat(
        &dir,
        name.as_str(),
        OFlags::WRONLY | OFlags::CREATE | OFlags::EXCL | OFlags::NOFOLLOW | OFlags::CLOEXEC,
        Mode::RUSR | Mode::WUSR,
    )?;
    let result = (|| {
        let mut file = File::from(fd);
        file.write_all(id.as_bytes())?;
        // Advisory preference: atomic replacement, not crash-durable storage.
        // Do not delay scheduled handoff for a disk flush.
        renameat(&dir, name.as_str(), &dir, target)?;
        Ok(())
    })();
    if result.is_err() {
        let _ = unlinkat(&dir, name.as_str(), AtFlags::empty());
    }
    result
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{PermissionsExt, symlink};
    #[test]
    fn separate_bounded_username_and_session_files() {
        let d = tempfile::tempdir().unwrap();
        std::fs::set_permissions(d.path(), std::fs::Permissions::from_mode(0o700)).unwrap();
        save(d.path(), "weston.desktop").unwrap();
        save_username(d.path(), "sample").unwrap();
        save_username(d.path(), "مستخدم").unwrap();
        assert_eq!(load_username(d.path()).unwrap(), "مستخدم");
        assert_eq!(load(d.path()).unwrap(), "weston.desktop");
        for invalid in ["", "bad\nname", "bad\0name", &"a".repeat(257)] {
            assert!(save_username(d.path(), invalid).is_err());
        }
        let maximum = "a".repeat(256);
        save_username(d.path(), &maximum).unwrap();
        assert_eq!(load_username(d.path()).unwrap(), maximum);
        // A valid prefix followed by more data must not be restored.
        std::fs::write(d.path().join("username"), "a".repeat(1024 * 1024)).unwrap();
        assert!(load_username(d.path()).is_err());
        std::fs::write(d.path().join("username"), [0xff]).unwrap();
        assert!(load_username(d.path()).is_err());
        std::fs::write(
            d.path().join("session"),
            format!("{}.desktopX", "a".repeat(248)),
        )
        .unwrap();
        assert!(load(d.path()).is_err());
    }

    #[test]
    fn username_rejects_unsafe_files_directories_and_temp_paths() {
        let d = tempfile::tempdir().unwrap();
        std::fs::set_permissions(d.path(), std::fs::Permissions::from_mode(0o700)).unwrap();
        let path = d.path().join("username");
        let check = || {
            assert!(load_username(d.path()).is_err());
            assert!(save_username(d.path(), "sample").is_err());
        };
        save_username(d.path(), "sample").unwrap();
        let stat = std::fs::metadata(&path).unwrap();
        assert_eq!(stat.permissions().mode() & 0o777, 0o600);
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o644)).unwrap();
        check();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).unwrap();
        let link = d.path().join("hardlink");
        std::fs::hard_link(&path, &link).unwrap();
        check();
        std::fs::remove_file(&link).unwrap();
        std::fs::remove_file(&path).unwrap();
        symlink("elsewhere", &path).unwrap();
        check();
        assert!(!d.path().join("elsewhere").exists());
        std::fs::remove_file(&path).unwrap();
        rustix::fs::mknodat(
            rustix::fs::CWD,
            &path,
            rustix::fs::FileType::Fifo,
            Mode::RUSR | Mode::WUSR,
            0,
        )
        .unwrap();
        check();
        std::fs::remove_file(&path).unwrap();
        let temp = d.path().join(format!(".username-{}", std::process::id()));
        symlink("elsewhere", &temp).unwrap();
        assert!(save_username(d.path(), "sample").is_err());
        assert!(!d.path().join("elsewhere").exists());
        std::fs::remove_file(temp).unwrap();
        save_username(d.path(), "sample").unwrap();
        let alias = d.path().join("alias");
        symlink(d.path(), &alias).unwrap();
        assert!(load_username(&alias).is_err());
        assert!(save_username(&alias, "sample").is_err());
        std::fs::set_permissions(d.path(), std::fs::Permissions::from_mode(0o777)).unwrap();
        check();
        assert!(load_username(Path::new("relative")).is_err());
    }

    #[test]
    fn private_atomic_id_only() {
        let d = tempfile::tempdir().unwrap();
        std::fs::set_permissions(d.path(), std::fs::Permissions::from_mode(0o700)).unwrap();
        save(d.path(), "weston.desktop").unwrap();
        assert_eq!(load(d.path()).unwrap(), "weston.desktop");
        save(d.path(), "hyprland.desktop").unwrap();
        assert_eq!(load(d.path()).unwrap(), "hyprland.desktop");
        assert!(save(d.path(), "../x.desktop").is_err());
        std::fs::remove_file(d.path().join("session")).unwrap();
        symlink("elsewhere", d.path().join("session")).unwrap();
        assert!(save(d.path(), "weston.desktop").is_err());
        assert!(load(d.path()).is_err());
        assert!(!d.path().join("elsewhere").exists());
        std::fs::set_permissions(d.path(), std::fs::Permissions::from_mode(0o777)).unwrap();
        assert!(save(d.path(), "weston.desktop").is_err());
    }
}
