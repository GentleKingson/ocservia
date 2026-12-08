use std::fs;
use std::os::unix::fs::{PermissionsExt as _, symlink};
use std::path::PathBuf;
use std::time::Duration;

use sha2::{Digest as _, Sha256};

use super::*;
use crate::fs::{TempOwner, ensure_operations_root, write_atomic};
use crate::runner::NativePackage;

// Exercise the runner's public operation boundary with disposable native
// package tools. No host package database or systemd state is changed.
struct NativeHost {
    root: TempRoot,
    intent: UpgradeIntent,
    target: PathBuf,
    baseline: PathBuf,
}

impl NativeHost {
    fn new(manager: NativePackage) -> Self {
        let root = TempRoot::new("native");
        let bin = root.path().join("usr/bin");
        fs::create_dir_all(&bin).expect("bin");
        let driver = bin.join("native-driver");
        fs::write(
            &driver,
            r#"#!/bin/sh
set -eu
root=${0%/usr/bin/*}
tool=${0##*/}
case "$tool:$1" in
  dpkg-query:*) printf 'install ok installed '; cat "$root/installed"; exit ;;
  rpm:-q) cat "$root/installed"; exit ;;
  dpkg-deb:*) cat "$3"; exit ;;
  rpm:-qp) cat "$4"; exit ;;
  curl:*) exit 28 ;;
  systemctl:is-enabled) exit 1 ;;
  systemctl:is-active)
    if [ -f "$root/unhealthy" ] && [ "$(cat "$root/installed")" = '1.2.3~rc.2-1' ]; then exit 1; fi
    exit ;;
  systemctl:*) exit ;;
esac
for arg do package=$arg; done
version=$(sed -n '2p' "$package")
if [ "$version" = '1.1.0-1' ] && [ -f "$root/rollback-fails" ]; then exit 1; fi
printf '%s\n' "$version" >"$root/installed"
"#,
        )
        .expect("driver");
        fs::set_permissions(&driver, fs::Permissions::from_mode(0o755)).expect("executable");
        for tool in ["dpkg-query", "dpkg-deb", "dpkg", "rpm", "systemctl", "curl"] {
            symlink(&driver, bin.join(tool)).expect("native tool");
        }
        if matches!(manager, NativePackage::Deb) {
            fs::create_dir_all(root.path().join("var/lib/dpkg")).expect("dpkg");
            fs::write(root.path().join("var/lib/dpkg/status"), "").expect("status");
        }
        fs::write(root.path().join("installed"), "1.1.0-1\n").expect("baseline version");
        let architecture = ocservia_contracts::agent_upgrade::runtime_architecture().expect("arch");
        let native_arch = if matches!(manager, NativePackage::Deb) {
            architecture
        } else if architecture == "amd64" {
            "x86_64"
        } else {
            "aarch64"
        };
        let spool = root.runner().spool_dir();
        ensure_operations_root(&spool).expect("spool");
        let target = spool.join(manager.filename("1.2.3-rc.2", architecture));
        let baseline = spool.join(manager.filename("1.1.0", architecture));
        let bytes = format!("ocservia-agent\n1.2.3~rc.2-1\n{native_arch}\n");
        write_atomic(&target, bytes.as_bytes(), TempOwner::Run).expect("target");
        write_atomic(
            &baseline,
            format!("ocservia-agent\n1.1.0-1\n{native_arch}\n").as_bytes(),
            TempOwner::Run,
        )
        .expect("baseline");
        let mut intent = new_intent(Sha256::digest(bytes.as_bytes()).into());
        intent.target_version = "1.2.3-rc.2".into();
        Self {
            root,
            intent,
            target,
            baseline,
        }
    }

    fn run(&self) -> Result<OperationState, UpgradeStoreError> {
        self.root
            .scheduler()
            .schedule_and_trigger(&self.intent)
            .expect("schedule");
        self.root
            .runner()
            .with_probe_schedule(2, Duration::ZERO)
            .run(&self.intent.operation_id.to_string())
    }

    fn installed(&self) -> String {
        fs::read_to_string(self.root.path().join("installed")).expect("installed")
    }

    fn directory(&self) -> PathBuf {
        self.root.ops().join(self.intent.operation_id.to_string())
    }
}

#[test]
fn native_upgrade_and_health_failure_use_the_same_confirmed_result_path() {
    for manager in [NativePackage::Deb, NativePackage::Rpm] {
        let host = NativeHost::new(manager);
        assert_eq!(host.run().expect("upgrade"), OperationState::Succeeded);
        assert_eq!(host.installed(), "1.2.3~rc.2-1\n");
        let (results, skipped) =
            read_recent_results_resilient(&host.root.ops(), 8).expect("feedback");
        assert_eq!(skipped, 0);
        assert_eq!(results[0].state, OperationState::Succeeded);
        assert_eq!(results[0].target_version, "1.2.3-rc.2");

        let host = NativeHost::new(manager);
        fs::write(host.root.path().join("unhealthy"), "").expect("health failure");
        assert_eq!(host.run().expect("rollback"), OperationState::RolledBack);
        assert_eq!(host.installed(), "1.1.0-1\n");
        let (results, skipped) =
            read_recent_results_resilient(&host.root.ops(), 8).expect("feedback");
        assert_eq!(skipped, 0);
        assert_eq!(results[0].state, OperationState::RolledBack);
    }
}

#[test]
fn wrong_native_identity_or_digest_never_reaches_installation() {
    for manager in [NativePackage::Deb, NativePackage::Rpm] {
        for (from, to) in [
            ("ocservia-agent", "another-package"),
            ("1.2.3~rc.2-1", "1.2.4-1"),
            ("1.2.3~rc.2-1\n", "1.2.3~rc.2-1\nforeign-"),
        ] {
            let mut host = NativeHost::new(manager);
            let wrong = fs::read_to_string(&host.target)
                .expect("metadata")
                .replace(from, to);
            fs::write(&host.target, &wrong).expect("wrong identity with authorized digest");
            host.intent.package_sha256 = Sha256::digest(wrong.as_bytes()).into();
            assert!(matches!(host.run(), Err(UpgradeStoreError::Package(_))));
            assert_eq!(host.installed(), "1.1.0-1\n");
        }

        let host = NativeHost::new(manager);
        fs::write(&host.target, b"tampered").expect("digest mismatch");
        assert!(matches!(host.run(), Err(UpgradeStoreError::Package(_))));
        assert_eq!(host.installed(), "1.1.0-1\n");

        let host = NativeHost::new(manager);
        fs::write(&host.baseline, b"another-package\n1.1.0-1\nforeign-arch\n")
            .expect("bad rollback package");
        assert!(matches!(host.run(), Err(UpgradeStoreError::Package(_))));
        assert_eq!(host.installed(), "1.1.0-1\n");
    }
}

#[test]
fn interrupted_rollback_keeps_the_original_baseline_and_terminal_evidence() {
    let host = NativeHost::new(NativePackage::Rpm);
    host.root
        .scheduler()
        .schedule_and_trigger(&host.intent)
        .expect("schedule");
    let directory = host.directory();
    write_atomic(
        &directory.join("previous-version"),
        b"1.1.0",
        TempOwner::Run,
    )
    .expect("baseline");
    write_atomic(
        &directory.join("rollback-reason"),
        b"interrupted health failure",
        TempOwner::Run,
    )
    .expect("rollback started");
    fs::write(host.root.path().join("installed"), "1.2.3~rc.2-1\n").expect("target installed");
    fs::remove_file(&host.target).expect("target no longer available");
    assert_eq!(
        host.run().expect("resume rollback"),
        OperationState::RolledBack
    );
    assert_eq!(host.installed(), "1.1.0-1\n");
    let evidence = fs::read(directory.join("result")).expect("result");
    host.root
        .force_state(&host.intent.operation_id, OperationState::Running);
    fs::remove_file(&host.baseline).expect("replay needs no packages");
    assert_eq!(
        host.run().expect("terminal replay"),
        OperationState::RolledBack
    );
    assert_eq!(
        fs::read(directory.join("result")).expect("unchanged"),
        evidence
    );
}

#[test]
fn rollback_failure_reports_failed_not_rolled_back() {
    let host = NativeHost::new(NativePackage::Deb);
    fs::write(host.root.path().join("unhealthy"), "").expect("health failure");
    fs::write(host.root.path().join("rollback-fails"), "").expect("rollback failure");
    assert!(matches!(host.run(), Err(UpgradeStoreError::Lifecycle(_))));
    let (results, skipped) = read_recent_results_resilient(&host.root.ops(), 8).expect("feedback");
    assert_eq!(skipped, 0);
    assert_eq!(results[0].state, OperationState::Failed);
    assert!(results[0].detail.contains("rollback failed"));
    assert_eq!(host.installed(), "1.2.3~rc.2-1\n");
}
