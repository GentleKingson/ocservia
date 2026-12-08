use ocservia_test_support::PrivateTempDir;

use super::*;

struct TempDb(std::path::PathBuf, #[allow(dead_code)] PrivateTempDir);
impl TempDb {
    fn new(label: &str) -> Self {
        let dir = PrivateTempDir::new("cj");
        let path = dir.join(format!("{label}.db"));
        Self(path, dir)
    }
    fn open(&self) -> Journal {
        Journal::open(&self.0).expect("open")
    }
}

#[test]
fn existing_journal_with_missing_fence_table_is_not_reinitialized() {
    let db = TempDb::new("missing-fence");
    let journal = db.open();
    journal
        .raise_owner_fence_epoch_floor(7)
        .expect("record fence");
    journal
        .connection
        .execute_batch("DROP TABLE agent_metadata")
        .expect("simulate missing critical state");
    drop(journal);
    assert!(matches!(
        Journal::open(&db.0),
        Err(rusqlite::Error::InvalidQuery)
    ));
}

#[test]
fn pragmas_corrupt_readonly_and_full_db_invariants() {
    let db = TempDb::new("pragmas");
    {
        let j = db.open();
        let mode: String = j
            .connection
            .pragma_query_value(None, "journal_mode", |r| r.get(0))
            .expect("m");
        let fk: bool = j
            .connection
            .pragma_query_value(None, "foreign_keys", |r| r.get(0))
            .expect("fk");
        let bt: u64 = j
            .connection
            .pragma_query_value(None, "busy_timeout", |r| r.get(0))
            .expect("bt");
        let sync: u8 = j
            .connection
            .pragma_query_value(None, "synchronous", |r| r.get(0))
            .expect("s");
        assert_eq!(mode.to_ascii_lowercase(), "wal");
        assert!(fk);
        assert_eq!((bt, sync), (5000, 2));
        assert_eq!(
            std::fs::metadata(&db.0).expect("md").permissions().mode() & 0o777,
            0o600
        );
    }

    // Corrupt database is refused.
    let corrupt = TempDb::new("corrupt");
    std::fs::write(&corrupt.0, b"not a sqlite database").expect("w");
    assert!(Journal::open(&corrupt.0).is_err());

    // Read-only database cannot accept a command (non-root only).
    let is_root = std::fs::read_to_string("/proc/self/status").is_ok_and(|st| {
        st.lines().any(|l| {
            l.strip_prefix("Uid:")
                .and_then(|r| r.split_whitespace().nth(1))
                == Some("0")
        })
    });
    if !is_root {
        let ro = TempDb::new("readonly");
        drop(ro.open());
        std::fs::set_permissions(&ro.0, std::fs::Permissions::from_mode(0o444)).expect("444");
        let res = Journal::open(&ro.0)
            .and_then(|mut j| j.accept_command(&[1; 16], &[2; 16], &[3; 32], 0, 10));
        std::fs::set_permissions(&ro.0, std::fs::Permissions::from_mode(0o600)).expect("600");
        assert!(res.is_err());
    }

    // Full database preserves the in-flight record when receipt persistence fails.
    let full = TempDb::new("full");
    let (key, cmd_id, payload) = ([1_u8; 16], [3_u8; 16], [2_u8; 32]);
    let mut j = full.open();
    j.accept_command(&key, &cmd_id, &payload, 0, 10)
        .expect("acc");
    j.transition_command(
        &key,
        &[CommandState::Accepted],
        CommandState::Running,
        None,
        None,
        10,
    )
    .expect("run");
    let _ = j
        .connection
        .pragma_update(None, "wal_checkpoint", "TRUNCATE");
    let pages: u32 = j
        .connection
        .pragma_query_value(None, "page_count", |r| r.get(0))
        .expect("p");
    j.connection
        .pragma_update(None, "max_page_count", pages)
        .expect("lim");
    assert!(
        j.transition_command_attested(
            &key,
            &[CommandState::Running],
            CommandState::Succeeded,
            Some(&vec![7; 900_000]),
            None,
            b"receipt",
            11
        )
        .is_err()
    );
    assert_eq!(
        j.command(&key).expect("read").expect("record").state,
        CommandState::Running
    );
}

#[test]
fn command_identity_replay_attested_proof_and_revision_commit() {
    let db = TempDb::new("cmd-attested");
    let (k1, c1) = (
        *uuid::Uuid::now_v7().as_bytes(),
        *uuid::Uuid::now_v7().as_bytes(),
    );
    {
        let mut j = db.open();
        assert!(matches!(
            j.accept_command(&k1, &c1, &[7; 32], 2, 10).expect("a"),
            AcceptOutcome::Accepted(_)
        ));
        assert!(matches!(
            j.accept_command(&k1, &c1, &[7; 32], 2, 11).expect("r"),
            AcceptOutcome::Replay(_)
        ));
        assert!(matches!(
            j.accept_command(&k1, uuid::Uuid::now_v7().as_bytes(), &[7; 32], 2, 12)
                .expect("ic1"),
            AcceptOutcome::IdentityConflict(_)
        ));
        assert!(matches!(
            j.accept_command(uuid::Uuid::now_v7().as_bytes(), &c1, &[7; 32], 2, 13)
                .expect("ic2"),
            AcceptOutcome::IdentityConflict(_)
        ));
        assert!(matches!(
            j.accept_command(&k1, &c1, &[8; 32], 2, 14).expect("pc"),
            AcceptOutcome::PayloadConflict(_)
        ));
        j.transition_command(
            &k1,
            &[CommandState::Accepted],
            CommandState::Running,
            None,
            None,
            15,
        )
        .expect("run");
        let done = j
            .transition_command_attested(
                &k1,
                &[CommandState::Running],
                CommandState::Succeeded,
                Some(b"exact-result"),
                None,
                b"opaque-root-receipt",
                16,
            )
            .expect("att");
        assert_eq!(
            (
                done.result.as_deref(),
                done.privileged_result_proof.as_deref()
            ),
            (
                Some(b"exact-result".as_slice()),
                Some(b"opaque-root-receipt".as_slice())
            )
        );
    }
    let mut j = db.open();
    let AcceptOutcome::Replay(rec) = j.accept_command(&k1, &c1, &[7; 32], 2, 17).expect("rep")
    else {
        panic!("expected replay");
    };
    assert_eq!(
        (
            rec.state,
            rec.result.as_deref(),
            rec.privileged_result_proof.as_deref()
        ),
        (
            CommandState::Succeeded,
            Some(b"exact-result".as_slice()),
            Some(b"opaque-root-receipt".as_slice())
        )
    );

    // External completion + applied resource revision commit atomically across restart.
    let (k2, c2) = (
        *uuid::Uuid::now_v7().as_bytes(),
        *uuid::Uuid::now_v7().as_bytes(),
    );
    j.accept_command(&k2, &c2, &[7; 32], 1, 20).expect("a");
    j.transition_command(
        &k2,
        &[CommandState::Accepted],
        CommandState::Running,
        None,
        None,
        21,
    )
    .expect("r");
    j.complete_external_with_revision_attested(
        &k2,
        &c2,
        AppliedResourceRevision {
            resource_type: "user",
            resource_key: "alice",
            revision: 2,
        },
        b"applied",
        b"proof",
        22,
    )
    .expect("c");
    drop(j);
    let j = db.open();
    assert_eq!(j.applied_revision("user", "alice").expect("rev"), Some(2));
    assert_eq!(
        j.command(&k2).expect("q").expect("rec").state,
        CommandState::Succeeded
    );
}

#[test]
fn telemetry_eviction_and_five_minute_offline_recovery() {
    let db = TempDb::new("telemetry");
    let mut j = db.open();
    let (sec, raw) = (
        *uuid::Uuid::now_v7().as_bytes(),
        *uuid::Uuid::now_v7().as_bytes(),
    );
    assert!(
        j.enqueue_telemetry(&TelemetryInsert {
            batch_id: &sec,
            priority: 1,
            observed_at: 10,
            expires_at: 100,
            payload: b"security",
            now: 20,
            max_bytes: 12
        })
        .expect("s")
    );
    assert!(
        !j.enqueue_telemetry(&TelemetryInsert {
            batch_id: &raw,
            priority: 4,
            observed_at: 11,
            expires_at: 100,
            payload: b"raw-data",
            now: 20,
            max_bytes: 12
        })
        .expect("r")
    );
    let pending = j.telemetry_pending(10, 20).expect("p");
    assert_eq!((pending.len(), pending[0].0), (1, sec));
    assert_eq!(j.telemetry_drop_counters().expect("d"), [0, 0, 0, 1]);
    j.acknowledge_telemetry_batch(&[sec]).expect("ack");
    assert_eq!(j.telemetry_pending(10, 20).expect("e").len(), 0);

    let recovery_secs = i64::try_from(OFFLINE_RECOVERY_RETENTION_SECONDS).expect("s");
    let (legacy, rec) = (
        *uuid::Uuid::now_v7().as_bytes(),
        *uuid::Uuid::now_v7().as_bytes(),
    );
    j.enqueue_telemetry(&TelemetryInsert {
        batch_id: &legacy,
        priority: 2,
        observed_at: 1_000,
        expires_at: 1_000 + 86_400,
        payload: b"legacy-day-window",
        now: 1_000,
        max_bytes: 1_024,
    })
    .expect("l");
    drop(j);
    let mut j = db.open();
    assert!(
        j.telemetry_pending(10, 1_299)
            .expect("b")
            .iter()
            .any(|x| x.0 == legacy)
    );
    assert!(
        j.telemetry_pending(10, 1_300)
            .expect("a")
            .iter()
            .all(|x| x.0 != legacy)
    );
    assert_eq!(j.telemetry_drop_counters().expect("d"), [0, 1, 0, 1]);
    j.enqueue_telemetry(&TelemetryInsert {
        batch_id: &rec,
        priority: 2,
        observed_at: 1_300,
        expires_at: 1_300 + recovery_secs,
        payload: b"reconnected",
        now: 1_300,
        max_bytes: 1_024,
    })
    .expect("rec");
    let pending = j.telemetry_pending(10, 1_301).expect("p");
    assert!(!pending.iter().any(|x| x.0 == legacy) && pending.iter().any(|x| x.0 == rec));
}

#[test]
fn legacy_effect_retirement_preserves_matching_records_and_refuses_ambiguity() {
    let db = TempDb::new("legacy-effects");
    let (key, command, hash) = ([1_u8; 16], [2_u8; 16], [3_u8; 32]);
    let mut journal = db.open();
    journal
        .accept_command(&key, &command, &hash, 2, 10)
        .expect("accept");
    journal.connection.execute_batch(
        "CREATE TABLE synthetic_effects (idempotency_key BLOB PRIMARY KEY, payload_sha256 BLOB, result BLOB, executed_at INTEGER);
         CREATE TABLE synthetic_effect_counter (singleton INTEGER PRIMARY KEY, executions INTEGER);
         INSERT INTO synthetic_effect_counter VALUES (1, 1);"
    ).expect("legacy tables");
    journal
        .connection
        .execute(
            "INSERT INTO synthetic_effects VALUES (?1,?2,?3,11)",
            rusqlite::params![key.as_slice(), hash.as_slice(), b"result"],
        )
        .expect("legacy effect");
    drop(journal);
    assert!(
        Journal::open(&db.0).is_err(),
        "effect without matching terminal record must fail closed"
    );
    let old = Connection::open(&db.0).expect("inspect legacy database");
    assert_eq!(
        old.query_row("SELECT count(*) FROM synthetic_effects", [], |row| row
            .get::<_, u32>(0))
            .expect("evidence unchanged"),
        1
    );
    old.execute(
        "UPDATE command_journal SET state='succeeded',result=?1,updated_at=11",
        [b"result"],
    )
    .expect("matching terminal evidence");
    drop(old);
    let migrated = db.open();
    let record = migrated
        .command(&key)
        .expect("read")
        .expect("record retained");
    assert_eq!(record.command_id, command);
    assert_eq!(record.state, CommandState::Succeeded);
    assert_eq!(record.result.as_deref(), Some(b"result".as_slice()));
    assert!(
        migrated
            .connection
            .prepare("SELECT * FROM synthetic_effects")
            .is_err()
    );
    assert!(
        migrated
            .connection
            .prepare("SELECT * FROM synthetic_effect_counter")
            .is_err()
    );
    assert_eq!(db.open().command(&key).expect("reopen"), Some(record));
}

#[test]
fn owner_fence_epoch_floor_is_monotonic_durable_and_concurrent_safe() {
    let db = TempDb::new("fence-floor");
    {
        let j = db.open();
        assert_eq!(j.owner_fence_epoch_floor().expect("0"), 0);
        assert_eq!(j.raise_owner_fence_epoch_floor(4).expect("4"), 4);
        assert_eq!(j.raise_owner_fence_epoch_floor(2).expect("4"), 4);
        assert_eq!(j.raise_owner_fence_epoch_floor(9).expect("9"), 9);
    }
    let stale = db.open();
    let current = db.open();
    assert_eq!(stale.owner_fence_epoch_floor().expect("9"), 9);
    assert_eq!(current.raise_owner_fence_epoch_floor(10).expect("10"), 10);
    assert_eq!(stale.raise_owner_fence_epoch_floor(6).expect("10"), 10);
    assert_eq!(stale.owner_fence_epoch_floor().expect("10"), 10);
}
