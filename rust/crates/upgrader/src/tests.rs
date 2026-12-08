use std::fs::{self, OpenOptions};
use std::io::Write as _;
use std::os::unix::fs::{OpenOptionsExt as _, PermissionsExt as _};
use std::path::{Path, PathBuf};
use std::sync::{Mutex, PoisonError};

use super::*;
use crate::fs::{TempOwner, write_atomic};
use crate::runner::write_terminal;
use crate::scheduler::load_state;
use ocservia_test_support::PrivateTempDir;

#[path = "runner_tests.rs"]
mod runner_tests;

static RUNNER_PROCESS_LOCK: Mutex<()> = Mutex::new(());

fn lock_runner_tests() -> std::sync::MutexGuard<'static, ()> {
    RUNNER_PROCESS_LOCK
        .lock()
        .unwrap_or_else(PoisonError::into_inner)
}

struct TempRoot(PrivateTempDir);
impl TempRoot {
    fn new(tag: &str) -> Self {
        Self(PrivateTempDir::new(&format!("upg-{tag}")))
    }
    fn path(&self) -> &Path {
        self.0.path()
    }
    fn ops(&self) -> PathBuf {
        self.0.join("var/lib/ocservia-upgrade/operations")
    }
    fn scheduler(&self) -> UpgradeScheduler {
        UpgradeScheduler::new(self.ops(), UpgradeTrigger::Disabled)
    }
    fn runner(&self) -> UpgradeRunner {
        UpgradeRunner::new(self.0.path().to_path_buf())
    }
    fn force_state(&self, op: &Uuid, state: OperationState) {
        write_atomic(
            &self.ops().join(op.to_string()).join("state"),
            format!("{}\n", state.as_str()).as_bytes(),
            TempOwner::Run,
        )
        .expect("force");
    }
}

fn new_intent(sha: [u8; 32]) -> UpgradeIntent {
    UpgradeIntent::new(
        *Uuid::now_v7().as_bytes(),
        *Uuid::now_v7().as_bytes(),
        "1.2.3",
        sha,
        ocservia_contracts::agent_upgrade::runtime_architecture().expect("arch"),
        [0x55; 32],
    )
    .expect("intent")
}

fn plant_tmp(path: &Path, bytes: &[u8]) {
    let mut f = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(path)
        .expect("tmp");
    f.write_all(bytes).expect("w");
    f.sync_all().expect("sync");
}

#[test]
fn scheduling_idempotency_conflict_and_active_slot() {
    let root = TempRoot::new("sched");
    let intent = new_intent([0x43; 32]);
    assert_eq!(
        root.scheduler().schedule_and_trigger(&intent).expect("1st"),
        ScheduleOutcome::Scheduled
    );
    assert_eq!(
        root.scheduler()
            .schedule_and_trigger(&intent)
            .expect("replay"),
        ScheduleOutcome::AlreadyScheduled
    );

    let mut conflict = intent.clone();
    conflict.package_sha256[0] ^= 1;
    assert!(matches!(
        root.scheduler().schedule_and_trigger(&conflict),
        Err(UpgradeStoreError::IdentityConflict)
    ));
    assert!(matches!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x44; 32])),
        Err(UpgradeStoreError::ActiveConflict)
    ));

    write_terminal(
        &root.ops().join(intent.operation_id.to_string()),
        &intent,
        OperationState::Succeeded,
        "installed",
    )
    .expect("terminal evidence");
    assert_eq!(
        root.scheduler()
            .schedule_and_trigger(&intent)
            .expect("terminal"),
        ScheduleOutcome::AlreadyScheduled
    );
    fs::remove_file(root.ops().join(".result-count")).expect("simulate pre-index runner");
    let (reports, _) = root
        .scheduler()
        .read_results()
        .expect("legacy result remains reportable");
    assert_eq!(reports[0].operation_id, intent.operation_id);
    assert!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x44; 32]))
            .is_err()
    );
    // A malformed count must not take the read-only legacy fallback. A
    // partial rebuild must not report history or admit a new intent.
    let count = root.ops().join(".result-count");
    write_atomic(&count, b"+1\n", TempOwner::Schedule).expect("malformed count");
    assert!(
        root.scheduler()
            .read_results()
            .expect_err("corrupt index")
            .to_string()
            .contains(".result-count is malformed")
    );
    write_atomic(
        &root.ops().join(".active-operation"),
        b"repair\n",
        TempOwner::Schedule,
    )
    .expect("simulate interrupted rebuild");
    assert!(
        root.scheduler()
            .read_results()
            .expect_err("partial rebuild")
            .to_string()
            .contains("repair was interrupted")
    );
    assert!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x44; 32]))
            .is_err()
    );
    write_atomic(
        &root.ops().join(".result-1"),
        b"stale slot\n",
        TempOwner::Schedule,
    )
    .expect("simulate interrupted rebuild with stale slot");
    root.scheduler()
        .repair_indexes()
        .expect("resume rebuilding indexes from existing evidence");
    assert!(!root.ops().join(".result-1").exists());
    assert_eq!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x44; 32]))
            .expect("next"),
        ScheduleOutcome::Scheduled
    );
}

#[test]
fn filesystem_substitution_and_unsafe_ancestry_are_rejected() {
    let root = TempRoot::new("subst");
    let sub = TempRoot::new("subst-target");
    let intent = new_intent([6; 32]);
    root.scheduler()
        .schedule_and_trigger(&intent)
        .expect("sched");
    let op_dir = root.ops().join(intent.operation_id.to_string());
    let (ip, sp) = (op_dir.join("intent"), op_dir.join("state"));
    let trusted = fs::read(&ip).expect("read");
    let outside = sub.path().join("outside");
    fs::write(&outside, "attacker").expect("w");

    fs::remove_file(&ip).expect("rm");
    std::os::unix::fs::symlink(&outside, &ip).expect("sym");
    assert!(matches!(
        root.scheduler().schedule_and_trigger(&intent),
        Err(UpgradeStoreError::Unsafe(_))
    ));
    fs::remove_file(&ip).expect("rm");
    write_atomic(&ip, &trusted, TempOwner::Schedule).expect("restore");

    fs::set_permissions(&sp, fs::Permissions::from_mode(0o644)).expect("644");
    assert!(matches!(
        root.scheduler().schedule_and_trigger(&intent),
        Err(UpgradeStoreError::Unsafe(_))
    ));
    fs::set_permissions(&sp, fs::Permissions::from_mode(0o600)).expect("600");

    let hl = op_dir.join("state.link");
    fs::hard_link(&sp, &hl).expect("hl");
    assert!(matches!(
        root.scheduler().schedule_and_trigger(&intent),
        Err(UpgradeStoreError::Unsafe(_))
    ));
    fs::remove_file(&hl).expect("rm");
}

#[test]
fn runner_input_validation_terminal_replay_and_spool_failure_recovery() {
    let _guard = lock_runner_tests();
    let sys_runner = UpgradeRunner::new(PathBuf::from("/"));
    for bad in ["../etc/shadow", "not-a-uuid", ""] {
        assert!(matches!(
            sys_runner.run(bad),
            Err(UpgradeStoreError::Invalid(_))
        ));
    }

    let root = TempRoot::new("term-spool");
    let t_intent = new_intent([9; 32]);
    root.scheduler().schedule_and_trigger(&t_intent).expect("s");
    let terminal = root.ops().join(t_intent.operation_id.to_string());
    write_terminal(&terminal, &t_intent, OperationState::Succeeded, "installed").expect("result");
    let evidence = fs::read(terminal.join("result")).expect("evidence");
    write_atomic(
        &root.ops().join(".result-count"),
        b"0\n",
        TempOwner::Schedule,
    )
    .expect("simulate interruption before the result index commit");
    root.force_state(&t_intent.operation_id, OperationState::Running);
    assert_eq!(
        root.runner()
            .run(&t_intent.operation_id.to_string())
            .expect("rep"),
        OperationState::Succeeded
    );
    assert_eq!(
        load_state(&terminal).expect("repaired"),
        OperationState::Succeeded
    );
    assert_eq!(
        fs::read(terminal.join("result")).expect("replay evidence"),
        evidence
    );

    let f_intent = new_intent([0x0b; 32]);
    root.scheduler().schedule_and_trigger(&f_intent).expect("s");
    let op_dir = root.ops().join(f_intent.operation_id.to_string());
    let stale = op_dir.join(format!(".result.run.tmp.{}", Uuid::now_v7()));
    let sched_tmp = op_dir.join(format!(".state.schedule.tmp.{}", Uuid::now_v7()));
    plant_tmp(&stale, b"incomplete");
    plant_tmp(&sched_tmp, b"accepted\n");
    assert!(matches!(
        root.runner().run(&f_intent.operation_id.to_string()),
        Err(UpgradeStoreError::Io(_))
    ));
    assert!(!stale.exists() && sched_tmp.exists());
    assert_eq!(load_state(&op_dir).expect("st"), OperationState::Failed);
}

#[test]
fn boot_resume_completes_only_committed_intents() {
    let root = TempRoot::new("resume");
    root.scheduler().resume().expect("no history");
    crate::fs::ensure_operations_root(&root.ops()).expect("interrupted first creation");
    write_atomic(
        &root.ops().join(".result-count"),
        b"0\n",
        TempOwner::Schedule,
    )
    .expect("interrupted index initialization");
    let intent = new_intent([0x72; 32]);
    root.scheduler()
        .schedule_and_trigger(&intent)
        .expect("schedule");
    let directory = root.ops().join(intent.operation_id.to_string());
    fs::remove_file(directory.join("state")).expect("interrupt commit");
    assert!(matches!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x73; 32])),
        Err(UpgradeStoreError::ActiveConflict)
    ));
    root.scheduler().resume().expect("recover intent");
    assert_eq!(
        load_state(&directory).expect("state"),
        OperationState::Accepted
    );
    fs::remove_file(directory.join("state")).expect("remove state");
    fs::remove_file(directory.join("intent")).expect("no authorization committed");
    root.scheduler().resume().expect("empty slot");
    assert!(!directory.join("state").exists());
    let intent = new_intent([0x74; 32]);
    assert_eq!(
        root.scheduler()
            .schedule_and_trigger(&intent)
            .expect("empty slot is not authorized"),
        ScheduleOutcome::Scheduled
    );
    let directory = root.ops().join(intent.operation_id.to_string());
    fs::remove_file(directory.join("state")).expect("remove state");
    fs::remove_file(directory.join("intent")).expect("no authorization committed");
    fs::remove_file(root.ops().join(".active-operation")).expect("lost index");
    assert!(matches!(
        root.scheduler().schedule_and_trigger(&intent),
        Err(UpgradeStoreError::Unsafe(_))
    ));
    root.scheduler()
        .repair_indexes()
        .expect("prove the store has no active intent");
    root.scheduler()
        .schedule_and_trigger(&intent)
        .expect("retry original intent");
    write_atomic(
        &root.ops().join(".active-operation"),
        b"../outside\n",
        TempOwner::Schedule,
    )
    .expect("bad pointer");
    assert!(root.scheduler().resume().is_err());
}

#[test]
fn read_recent_results_ordering_drift_and_permissions() {
    let root = TempRoot::new("recent");
    let (a, b) = (new_intent([0x43; 32]), new_intent([0x44; 32]));
    root.scheduler().schedule_and_trigger(&a).expect("a");
    write_terminal(
        &root.ops().join(a.operation_id.to_string()),
        &a,
        OperationState::Succeeded,
        "activated",
    )
    .expect("ta");
    root.scheduler().schedule_and_trigger(&b).expect("b");
    write_terminal(
        &root.ops().join(b.operation_id.to_string()),
        &b,
        OperationState::Failed,
        "spool missing",
    )
    .expect("tb");

    let (res, skipped) = root.scheduler().read_results().expect("res");
    assert_eq!(skipped, 0);
    assert_eq!(
        (res.len(), res[0].operation_id, res[1].operation_id),
        (2, b.operation_id, a.operation_id)
    );

    let a_res = root.ops().join(a.operation_id.to_string()).join("result");
    fs::set_permissions(&a_res, fs::Permissions::from_mode(0o644)).expect("644");
    let (res, skipped) = root.scheduler().read_results().expect("isolate unsafe");
    assert_eq!(
        (skipped, res.len(), res[0].operation_id),
        (1, 1, b.operation_id)
    );
    fs::set_permissions(&a_res, fs::Permissions::from_mode(0o600)).expect("600");

    let drifted = fs::read_to_string(&a_res)
        .expect("record")
        .replace(&a.operation_id.to_string(), &Uuid::now_v7().to_string());
    write_atomic(&a_res, drifted.as_bytes(), TempOwner::Run).expect("drift fixture");
    let (resilient, skipped) = root.scheduler().read_results().expect("resilient");
    assert_eq!(
        (skipped, resilient.len(), resilient[0].operation_id),
        (1, 1, b.operation_id)
    );
    assert!(
        root.scheduler()
            .schedule_and_trigger(&new_intent([0x45; 32]))
            .is_err()
    );
}

#[test]
fn indexed_history_rotates_without_consuming_evidence() {
    let root = TempRoot::new("result-rotation");
    let scheduler = root.scheduler();
    let mut ids = Vec::new();
    for _ in 0..10 {
        let intent = new_intent([0x43; 32]);
        scheduler.schedule_and_trigger(&intent).expect("schedule");
        write_terminal(
            &root.ops().join(intent.operation_id.to_string()),
            &intent,
            OperationState::Succeeded,
            "installed",
        )
        .expect("settle");
        ids.push(intent.operation_id);
    }
    let newest = ids[6..].iter().copied().rev().collect::<Vec<_>>();
    for history in [&ids[..4], &ids[4..6], &ids[..4]] {
        let (results, skipped) = scheduler.read_results().expect("feedback");
        assert_eq!(skipped, 0);
        assert_eq!(
            results
                .into_iter()
                .map(|item| item.operation_id)
                .collect::<Vec<_>>(),
            [&newest[..], history].concat()
        );
    }

    write_atomic(
        &root.ops().join(".result-4"),
        b"damaged\n",
        TempOwner::Schedule,
    )
    .expect("damage an older slot");
    let (results, skipped) = scheduler.read_results().expect("damaged window");
    assert_eq!(skipped, 1);
    assert!(results.iter().any(|result| result.operation_id == ids[5]));
    assert!(
        scheduler
            .clone()
            .schedule_and_trigger(&new_intent([0x44; 32]))
            .is_err(),
        "admission must remember the fault after the cursor advances"
    );
    let (results, skipped) = scheduler.read_results().expect("next healthy window");
    assert_eq!(skipped, 0);
    assert_eq!(
        results
            .into_iter()
            .map(|result| result.operation_id)
            .collect::<Vec<_>>(),
        [&newest[..], &ids[..4]].concat()
    );
}
