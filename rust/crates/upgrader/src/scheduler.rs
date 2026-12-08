use std::fs::{self, File};
use std::io::{self, Read as _};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};

use rustix::fs::{Mode, OFlags};
use rustix::io::Errno;
use sha2::{Digest as _, Sha256};
use uuid::Uuid;

use crate::fs::{
    TempOwner, UpgradeLock, cleanup_stale_temporaries, create_operation_dir, decode_record_lines,
    ensure_operations_root, expect_line, open_operations_root, parse_canonical_operation,
    parse_line_digest, parse_line_uuid, parse_line_value, validate_directory_strict,
    validate_record_metadata, write_atomic,
};
use crate::{
    EXECUTION_LOCK_FILE, OperationState, RECORD_SCHEMA_VERSION, SCHEDULE_LOCK_FILE,
    ScheduleOutcome, UPGRADE_UNIT_TEMPLATE, UpgradeIntent, UpgradeStoreError, UpgradeTrigger,
};

const ACTIVE: &str = ".active-operation";
const INDEX: &str = ".result-count";
const REPAIR_REQUIRED: UpgradeStoreError = UpgradeStoreError::Unsafe(
    "upgrade indexes unavailable; run ocservia-upgrader --repair-indexes",
);
const ACTIVE_MISSING: UpgradeStoreError = UpgradeStoreError::Unsafe(
    ".active-operation is missing; run ocservia-upgrader --repair-indexes",
);
const COUNT_MISSING: UpgradeStoreError =
    UpgradeStoreError::Unsafe(".result-count is missing; run ocservia-upgrader --repair-indexes");
const REPAIR_INTERRUPTED: UpgradeStoreError = UpgradeStoreError::Unsafe(
    "upgrade index repair was interrupted; rerun ocservia-upgrader --repair-indexes",
);
const BOUNDARY_MISMATCH: UpgradeStoreError = UpgradeStoreError::Unsafe(
    "active operation and result index boundary disagree; run ocservia-upgrader --repair-indexes",
);

struct IndexHeaders {
    active: Option<Uuid>,
    count: Option<u64>,
}

/// privd-facing durable scheduling boundary: commit-first, then a fixed
/// best-effort unit start. Never executes any package lifecycle itself.
#[derive(Clone, Debug)]
pub struct UpgradeScheduler {
    operations_dir: PathBuf,
    trigger: UpgradeTrigger,
    history_cursor: Arc<AtomicU64>,
    sampled_damage: Arc<AtomicBool>,
}

impl UpgradeScheduler {
    #[must_use]
    pub fn new(operations_dir: PathBuf, trigger: UpgradeTrigger) -> Self {
        Self {
            operations_dir,
            trigger,
            history_cursor: Arc::default(),
            sampled_damage: Arc::default(),
        }
    }

    /// A scheduler that never persists or triggers; for tests of unrelated
    /// privd request families only.
    #[must_use]
    pub fn disabled() -> Self {
        Self::new(PathBuf::new(), UpgradeTrigger::Disabled)
    }

    /// Resumes the last scheduled non-terminal operation after a host restart.
    /// Only the fixed active-operation pointer is read, never the history.
    ///
    /// # Errors
    /// Refuses unsafe recovery records or a failed systemd handoff.
    pub fn resume(&self) -> Result<(), UpgradeStoreError> {
        if !self.open_existing_root()? {
            return Ok(());
        }
        let operation = {
            let _schedule = UpgradeLock::acquire_schedule(&self.operations_dir)?;
            let Some(operation) = active_operation(&self.operations_dir)? else {
                return Ok(());
            };
            let directory = self.operations_dir.join(operation.to_string());
            let (intent, state) = match read_operation_pieces(&directory)? {
                OperationPieces::Complete { intent, state } => (intent, Some(state)),
                OperationPieces::Partial {
                    intent: Some(intent),
                } => (intent, None),
                OperationPieces::Absent => return Err(REPAIR_REQUIRED),
                // No immutable intent was committed; only the original command may retry.
                OperationPieces::Partial { intent: None } => {
                    return Ok(());
                }
            };
            if intent.operation_id != operation {
                return Err(UpgradeStoreError::Unsafe(
                    "active upgrade identity mismatch",
                ));
            }
            if state.is_some_and(OperationState::is_terminal) {
                return Ok(());
            }
            if state.is_none() {
                self.commit_intent(&intent)?;
            }
            operation
        };
        self.trigger(operation)
    }

    /// Commits the immutable intent (or replays an identical one) and starts
    /// the fixed upgrader unit.
    ///
    /// # Errors
    ///
    /// Rejects identity conflicts, concurrent active operations, and unsafe
    /// durable state before anything is triggered.
    pub fn schedule_and_trigger(
        &self,
        intent: &UpgradeIntent,
    ) -> Result<ScheduleOutcome, UpgradeStoreError> {
        if !self.open_existing_root()? {
            ensure_operations_root(&self.operations_dir)?;
        }
        let operation_dir = self.operations_dir.join(intent.operation_id.to_string());
        let outcome = {
            let _schedule = UpgradeLock::acquire_schedule(&self.operations_dir)?;
            let pieces = read_operation_pieces(&operation_dir)?;
            if let OperationPieces::Partial {
                intent: Some(existing),
            }
            | OperationPieces::Complete {
                intent: existing, ..
            } = &pieces
                && existing != intent
            {
                return Err(UpgradeStoreError::IdentityConflict);
            }
            if matches!(pieces, OperationPieces::Complete { state, .. } if state.is_terminal()) {
                read_operation_result(&operation_dir, intent.operation_id)?
                    .ok_or(REPAIR_REQUIRED)?;
                return Ok(ScheduleOutcome::AlreadyScheduled);
            }
            if matches!(pieces, OperationPieces::Partial { intent: None })
                && read_operation_result(&operation_dir, intent.operation_id)?.is_some()
            {
                return Err(REPAIR_REQUIRED);
            }
            let (active, count) = self.indexes_for_scheduling()?;
            let pending = self.check_result_boundary(active, count)?;
            let latest = count
                .checked_sub(1)
                .map(|slot| self.result_slot(slot))
                .transpose()?;
            let new_intent = matches!(
                pieces,
                OperationPieces::Absent | OperationPieces::Partial { intent: None }
            );
            if new_intent && (pending || (active == Some(intent.operation_id) && latest == active))
            {
                return Err(BOUNDARY_MISMATCH);
            }
            if active != Some(intent.operation_id) {
                if matches!(
                    pieces,
                    OperationPieces::Complete { .. } | OperationPieces::Partial { intent: Some(_) }
                ) {
                    return Err(REPAIR_REQUIRED);
                }
                if let Some(operation) = active {
                    let directory = self.operations_dir.join(operation.to_string());
                    match read_operation_pieces(&directory)? {
                        OperationPieces::Complete { intent, state }
                            if intent.operation_id == operation && state.is_terminal() =>
                        {
                            if latest != Some(operation)
                                || read_operation_result(&directory, operation)?
                                    .is_none_or(|result| result.state != state)
                            {
                                return Err(BOUNDARY_MISMATCH);
                            }
                        }
                        OperationPieces::Partial { intent: None } => {
                            // Publishing the pointer does not authorize an upgrade.
                            if read_operation_result(&directory, operation)?.is_some()
                                || latest == Some(operation)
                            {
                                return Err(REPAIR_REQUIRED);
                            }
                        }
                        OperationPieces::Absent => return Err(REPAIR_REQUIRED),
                        _ => return Err(UpgradeStoreError::ActiveConflict),
                    }
                }
            }
            if new_intent
                && (self.sampled_damage.load(Ordering::Relaxed)
                    || self.sample_results(active, count, latest.map(Ok), false).1 != 0)
            {
                return Err(REPAIR_REQUIRED);
            }
            if matches!(pieces, OperationPieces::Complete { .. }) {
                ScheduleOutcome::AlreadyScheduled
            } else {
                cleanup_stale_temporaries(&operation_dir, TempOwner::Schedule)?;
                if matches!(pieces, OperationPieces::Absent) {
                    if active == Some(intent.operation_id) {
                        return Err(REPAIR_REQUIRED);
                    }
                    create_operation_dir(&operation_dir)?;
                }
                self.commit_intent(intent)?;
                ScheduleOutcome::Scheduled
            }
        };
        self.trigger(intent.operation_id)?;
        Ok(outcome)
    }

    fn commit_intent(&self, intent: &UpgradeIntent) -> Result<(), UpgradeStoreError> {
        // Publish recovery before authorization so no committed intent can be
        // invisible at boot. An empty slot still authorizes no execution.
        self.record_active_operation(Some(intent.operation_id))?;
        let directory = self.operations_dir.join(intent.operation_id.to_string());
        write_atomic(
            &directory.join("intent"),
            intent.render().as_bytes(),
            TempOwner::Schedule,
        )?;
        write_atomic(&directory.join("state"), b"accepted\n", TempOwner::Schedule)
    }

    fn record_active_operation(&self, operation: Option<Uuid>) -> Result<(), UpgradeStoreError> {
        write_atomic(
            &self.operations_dir.join(ACTIVE),
            operation
                .map_or_else(|| "idle\n".to_owned(), |id| format!("{id}\n"))
                .as_bytes(),
            TempOwner::Schedule,
        )
    }

    fn trigger(&self, operation_id: Uuid) -> Result<(), UpgradeStoreError> {
        match self.trigger {
            UpgradeTrigger::Disabled => Ok(()),
            UpgradeTrigger::Systemd => {
                let unit = UPGRADE_UNIT_TEMPLATE.replace("{operation}", &operation_id.to_string());
                let status = Command::new("/usr/bin/systemctl")
                    .arg("start")
                    .arg(&unit)
                    .status()
                    .map_err(UpgradeStoreError::Io)?;
                if status.success() {
                    Ok(())
                } else {
                    Err(UpgradeStoreError::Io(io::Error::other(format!(
                        "systemctl start {unit} failed"
                    ))))
                }
            }
        }
    }

    fn open_existing_root(&self) -> Result<bool, UpgradeStoreError> {
        match open_operations_root(&self.operations_dir, false) {
            Ok(()) => Ok(true),
            Err(UpgradeStoreError::Io(error)) if error.kind() == io::ErrorKind::NotFound => {
                Ok(false)
            }
            Err(error) => Err(error),
        }
    }
}

pub(crate) fn active_operation(root: &Path) -> Result<Option<Uuid>, UpgradeStoreError> {
    parse_active(&index_record(&root.join(ACTIVE), 64)?.ok_or(ACTIVE_MISSING)?)
}

fn parse_active(raw: &str) -> Result<Option<Uuid>, UpgradeStoreError> {
    const MALFORMED: UpgradeStoreError = UpgradeStoreError::Unsafe(
        ".active-operation is malformed; run ocservia-upgrader --repair-indexes",
    );
    match raw {
        "idle\n" => Ok(None),
        "repair\n" => Err(REPAIR_INTERRUPTED),
        _ => parse_canonical_operation(raw.strip_suffix('\n').ok_or(MALFORMED)?)
            .map(Some)
            .map_err(|_| MALFORMED),
    }
}

fn index_record(path: &Path, limit: usize) -> Result<Option<String>, UpgradeStoreError> {
    optional_text_record(path, limit).map_err(|error| {
        index_error(&format!(
            "unreadable upgrade index {}: {error}",
            path.display()
        ))
    })
}

fn index_error(detail: &str) -> UpgradeStoreError {
    UpgradeStoreError::Io(io::Error::other(format!(
        "{detail}; run ocservia-upgrader --repair-indexes"
    )))
}

pub(crate) enum OperationPieces {
    Absent,
    /// The operation directory exists but no state was committed yet. A
    /// missing `intent` marks a crash between directory creation and the
    /// intent commit; the identical retry completes it.
    Partial {
        intent: Option<UpgradeIntent>,
    },
    Complete {
        intent: UpgradeIntent,
        state: OperationState,
    },
}

pub(crate) fn read_operation_pieces(
    operation_dir: &Path,
) -> Result<OperationPieces, UpgradeStoreError> {
    match fs::symlink_metadata(operation_dir) {
        Err(error) if error.kind() == io::ErrorKind::NotFound => {
            return Ok(OperationPieces::Absent);
        }
        Err(error) => return Err(UpgradeStoreError::Io(error)),
        Ok(_) => {}
    }
    validate_directory_strict(operation_dir)?;
    let intent_path = operation_dir.join("intent");
    let state_path = operation_dir.join("state");
    let present = |path: &Path| match fs::symlink_metadata(path) {
        Ok(_) => Ok(true),
        Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(false),
        Err(error) => Err(error),
    };
    let intent_present = present(&intent_path)?;
    let state_present = present(&state_path)?;
    match (intent_present, state_present) {
        (false, false) => Ok(OperationPieces::Partial { intent: None }),
        (true, false) => Ok(OperationPieces::Partial {
            intent: Some(load_intent(operation_dir)?),
        }),
        (true, true) => Ok(OperationPieces::Complete {
            intent: load_intent(operation_dir)?,
            state: load_state(operation_dir)?,
        }),
        (false, true) => Err(UpgradeStoreError::Unsafe(
            "durable operation state exists without its immutable intent",
        )),
    }
}

pub(crate) fn load_intent(operation_dir: &Path) -> Result<UpgradeIntent, UpgradeStoreError> {
    UpgradeIntent::parse(&read_record(&operation_dir.join("intent"), 1024)?)
}

pub(crate) fn load_state(operation_dir: &Path) -> Result<OperationState, UpgradeStoreError> {
    OperationState::parse(&read_record(&operation_dir.join("state"), 64)?)
}

pub(crate) fn read_record(path: &Path, limit: usize) -> Result<Vec<u8>, UpgradeStoreError> {
    let fd = rustix::fs::open(
        path,
        OFlags::RDONLY | OFlags::NOFOLLOW | OFlags::NONBLOCK | OFlags::CLOEXEC,
        Mode::empty(),
    )
    .map_err(path_error)?;
    let file = File::from(fd);
    validate_record_metadata(&file.metadata()?)?;
    let mut bytes = Vec::new();
    file.take(limit as u64 + 1).read_to_end(&mut bytes)?;
    if bytes.len() > limit {
        return Err(UpgradeStoreError::Unsafe(
            "durable record exceeds its bound",
        ));
    }
    Ok(bytes)
}

pub(crate) fn optional_text_record(
    path: &Path,
    limit: usize,
) -> Result<Option<String>, UpgradeStoreError> {
    match read_record(path, limit) {
        Ok(bytes) => String::from_utf8(bytes)
            .map(Some)
            .map_err(|_| UpgradeStoreError::Unsafe("durable record is not UTF-8")),
        Err(UpgradeStoreError::Io(error)) if error.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(error) => Err(error),
    }
}

pub(crate) fn path_error(error: Errno) -> UpgradeStoreError {
    if error == Errno::LOOP || error == Errno::NOTDIR {
        return UpgradeStoreError::Unsafe(
            "trusted upgrade path contains a symlink or unexpected file",
        );
    }
    UpgradeStoreError::Io(io::Error::from(error))
}

/// One durable terminal upgrade outcome read back from the fixed store.
#[derive(Clone, PartialEq, Eq, Debug)]
pub struct DurableUpgradeResult {
    pub operation_id: Uuid,
    pub state: OperationState,
    pub target_version: String,
    pub package_sha256: [u8; 32],
    pub completed_unix: u64,
    pub detail: String,
    pub result_sha256: [u8; 32],
}

impl UpgradeScheduler {
    fn indexes_for_scheduling(&self) -> Result<(Option<Uuid>, u64), UpgradeStoreError> {
        if let Some(IndexHeaders { active, count }) = self.index_headers()? {
            return Ok((active, count.ok_or(COUNT_MISSING)?));
        }
        self.record_result_count(0)?;
        self.record_active_operation(None)?;
        Ok((None, 0))
    }

    // No headers means pristine storage or an interrupted first initialization.
    // When the active pointer exists, an absent count is never equivalent to zero.
    fn index_headers(&self) -> Result<Option<IndexHeaders>, UpgradeStoreError> {
        let active = index_record(&self.operations_dir.join(ACTIVE), 64)?;
        if let Some(active) = active {
            return Ok(Some(IndexHeaders {
                active: parse_active(&active)?,
                count: self.result_count()?,
            }));
        }
        if self.result_count()?.is_some_and(|count| count != 0) {
            return Err(ACTIVE_MISSING);
        }
        // Only the locks and an already committed zero count can be present.
        // Other residue (including abandoned temporary files) needs repair.
        for entry in fs::read_dir(&self.operations_dir)?.take(4) {
            let name = entry?.file_name();
            if !matches!(
                name.to_str(),
                Some(INDEX | SCHEDULE_LOCK_FILE | EXECUTION_LOCK_FILE)
            ) {
                return Err(ACTIVE_MISSING);
            }
        }
        Ok(None)
    }

    fn result_count(&self) -> Result<Option<u64>, UpgradeStoreError> {
        index_record(&self.operations_dir.join(INDEX), 24)?
            .map(|text| {
                if text == "repair\n" {
                    return Err(REPAIR_INTERRUPTED);
                }
                text.strip_suffix('\n')
                    .and_then(|value| value.parse::<u64>().ok())
                    .filter(|count| text == format!("{count}\n"))
                    .ok_or(UpgradeStoreError::Unsafe(
                        ".result-count is malformed; run ocservia-upgrader --repair-indexes",
                    ))
            })
            .transpose()
    }

    fn optional_result_slot(&self, slot: u64) -> Result<Option<Uuid>, UpgradeStoreError> {
        index_record(&self.operations_dir.join(format!(".result-{slot}")), 37)?
            .map(|raw| {
                raw.strip_suffix('\n')
                    .and_then(|id| parse_canonical_operation(id).ok())
                    .ok_or_else(|| index_error(&format!(".result-{slot} is malformed")))
            })
            .transpose()
    }

    fn result_slot(&self, slot: u64) -> Result<Uuid, UpgradeStoreError> {
        self.optional_result_slot(slot)?
            .ok_or_else(|| index_error(&format!(".result-{slot} is missing")))
    }

    // A result can be interrupted between publishing its slot and the count.
    // No slot beyond the published count may name a different operation.
    fn check_result_boundary(
        &self,
        active: Option<Uuid>,
        count: u64,
    ) -> Result<bool, UpgradeStoreError> {
        let pending = self.optional_result_slot(count)?;
        if (count != 0 && active.is_none()) || (pending.is_some() && pending != active) {
            return Err(BOUNDARY_MISMATCH);
        }
        Ok(pending.is_some())
    }

    fn write_result_slot(&self, slot: u64, operation: Uuid) -> Result<(), UpgradeStoreError> {
        write_atomic(
            &self.operations_dir.join(format!(".result-{slot}")),
            format!("{operation}\n").as_bytes(),
            TempOwner::Schedule,
        )
    }

    fn record_result_count(&self, count: u64) -> Result<(), UpgradeStoreError> {
        write_atomic(
            &self.operations_dir.join(INDEX),
            format!("{count}\n").as_bytes(),
            TempOwner::Schedule,
        )
    }

    /// Indexes an already durable result, then publishes its terminal state. On
    /// replay only the active operation can be awaiting either of these writes.
    pub(crate) fn finalize_result(
        &self,
        result_dir: &Path,
        id: Uuid,
        state: OperationState,
    ) -> Result<(), UpgradeStoreError> {
        let _schedule = UpgradeLock::acquire_schedule(&self.operations_dir)?;
        if active_operation(&self.operations_dir)? != Some(id) {
            return Err(REPAIR_REQUIRED);
        }
        let count = self.result_count()?.ok_or(COUNT_MISSING)?;
        self.check_result_boundary(Some(id), count)?;
        if count == 0 || self.result_slot(count - 1)? != id {
            let next = count.checked_add(1).ok_or(REPAIR_REQUIRED)?;
            self.write_result_slot(count, id)?;
            self.record_result_count(next)?;
        }
        write_atomic(
            &result_dir.join("state"),
            format!("{}\n", state.as_str()).as_bytes(),
            TempOwner::Run,
        )
    }

    /// Reads at most eight terminal results. The four newest slots are tried
    /// first (including the active slot); the rest rotate through older evidence. Advancing the cursor
    /// is only a sampling decision, not an acknowledgement.
    ///
    /// # Errors
    /// Refuses an unsafe store or malformed index header.
    pub fn read_results(&self) -> Result<(Vec<DurableUpgradeResult>, usize), UpgradeStoreError> {
        if !self.open_existing_root()? {
            return Ok((Vec::new(), 0));
        }
        let _schedule = UpgradeLock::acquire_schedule(&self.operations_dir)?;
        let Some(IndexHeaders { active, count }) = self.index_headers()? else {
            return Ok((Vec::new(), 0));
        };
        let Some(count) = count else {
            // A pre-index runner can leave trusted evidence for exactly the
            // operation named by the active pointer. This never admits work.
            let id = active.ok_or(COUNT_MISSING)?;
            let result = read_operation_result(&self.operations_dir.join(id.to_string()), id)?
                .ok_or(COUNT_MISSING)?;
            tracing::warn!(%id, error = %COUNT_MISSING, "reporting only the trusted active upgrade result");
            return Ok((vec![result], 0));
        };
        if self.check_result_boundary(active, count)? {
            tracing::warn!(
                count,
                "upgrade result slot exists beyond the published count"
            );
        }
        let latest = count.checked_sub(1).map(|slot| self.result_slot(slot));
        Ok(self.sample_results(active, count, latest, true))
    }

    // Both telemetry and admission sample under the scheduling lock.
    fn sample_results(
        &self,
        active: Option<Uuid>,
        count: u64,
        latest: Option<Result<Uuid, UpgradeStoreError>>,
        advance_cursor: bool,
    ) -> (Vec<DurableUpgradeResult>, usize) {
        let mut results = Vec::new();
        let mut skipped = 0;
        // When a previously installed runner writes its own result during a
        // native update, it cannot update this index. Read that one exact
        // operation for feedback; only explicit repair imports the old store.
        let unindexed = active.filter(|id| !matches!(&latest, Some(Ok(head)) if head == id));
        if let Some(id) = unindexed {
            match read_operation_result(&self.operations_dir.join(id.to_string()), id) {
                Ok(Some(record)) => results.push(record),
                Ok(None) => {}
                Err(error) => {
                    skipped += 1;
                    tracing::warn!(%id, error = %error, "skipping corrupt active upgrade result");
                }
            }
        }
        let history = count.saturating_sub(4 - u64::from(unindexed.is_some()));
        let start = self
            .history_cursor
            .load(Ordering::Relaxed)
            .min(history.saturating_sub(1));
        let end = start.saturating_add(4).min(history);
        let slots = (history..count.saturating_sub(1)).rev().chain(start..end);
        for candidate in latest
            .into_iter()
            .chain(slots.map(|slot| self.result_slot(slot)))
        {
            match candidate.and_then(|id| {
                read_operation_result(&self.operations_dir.join(id.to_string()), id)?
                    .ok_or(REPAIR_REQUIRED)
            }) {
                Ok(record) => results.push(record),
                Err(error) => {
                    skipped += 1;
                    tracing::warn!(error = %error, "skipping corrupt indexed upgrade result");
                }
            }
        }
        // Latch sampled damage for admission without pinning telemetry's cursor.
        if skipped != 0 {
            self.sampled_damage.store(true, Ordering::Relaxed);
        }
        if advance_cursor {
            self.history_cursor
                .store(if end == history { 0 } else { end }, Ordering::Relaxed);
        }
        (results, skipped)
    }

    /// Explicit offline repair/import of the derived indexes. Original intents
    /// and results are never changed, including when repair fails.
    ///
    /// # Errors
    /// Rejects ambiguous active operations, corrupt evidence, or concurrent execution.
    pub fn repair_indexes(&self) -> Result<(), UpgradeStoreError> {
        if !self.open_existing_root()? {
            return Ok(());
        }
        let _execution = UpgradeLock::acquire_execution(&self.operations_dir)?;
        let _schedule = UpgradeLock::acquire_schedule(&self.operations_dir)?;
        let mut finished = Vec::new();
        let mut active = None;
        let mut slots = Vec::new();
        for entry in fs::read_dir(&self.operations_dir)? {
            let entry = entry?;
            let name = entry.file_name();
            let name = name.to_str().ok_or(REPAIR_REQUIRED)?;
            if name.starts_with('.') {
                if let Some(raw) = name.strip_prefix(".result-")
                    && let Ok(slot) = raw.parse::<u64>()
                    && raw == slot.to_string()
                {
                    slots.push((slot, entry.path()));
                }
                continue;
            }
            let id = parse_canonical_operation(name)?;
            let result = read_operation_result(&entry.path(), id)?;
            let (intent, state) = match read_operation_pieces(&entry.path())? {
                OperationPieces::Partial { intent: None } => continue,
                OperationPieces::Partial {
                    intent: Some(intent),
                } => (intent, None),
                OperationPieces::Complete { intent, state } => (intent, Some(state)),
                OperationPieces::Absent => return Err(REPAIR_REQUIRED),
            };
            if intent.operation_id != id {
                return Err(REPAIR_REQUIRED);
            }
            if let Some(result) = result {
                finished.push((result.completed_unix, id, result.state));
            } else if state.is_some_and(OperationState::is_terminal) || active.replace(id).is_some()
            {
                return Err(REPAIR_REQUIRED);
            }
        }
        finished.sort_unstable_by_key(|(time, id, _)| (*time, *id));
        // Invalidate both old indexes before overwriting slots so an interrupted
        // repair cannot admit a new operation or expose a partially rebuilt index.
        write_atomic(
            &self.operations_dir.join(ACTIVE),
            b"repair\n",
            TempOwner::Schedule,
        )?;
        write_atomic(
            &self.operations_dir.join(INDEX),
            b"repair\n",
            TempOwner::Schedule,
        )?;
        let count = finished.len() as u64;
        // A rebuild can shrink the count. Do not leave a stale slot at the
        // new boundary where it would look like an interrupted append.
        for (slot, path) in slots {
            if slot >= count {
                fs::remove_file(path)?;
            }
        }
        for (slot, &(_, id, state)) in (0_u64..).zip(&finished) {
            self.write_result_slot(slot, id)?;
            let directory = self.operations_dir.join(id.to_string());
            if load_state(&directory)? != state {
                write_atomic(
                    &directory.join("state"),
                    format!("{}\n", state.as_str()).as_bytes(),
                    TempOwner::Schedule,
                )?;
            }
        }
        self.record_result_count(count)?;
        self.record_active_operation(active.or_else(|| finished.last().map(|(_, id, _)| *id)))
    }
}

pub(crate) fn read_operation_result(
    record_dir: &Path,
    candidate: Uuid,
) -> Result<Option<DurableUpgradeResult>, UpgradeStoreError> {
    validate_directory_strict(record_dir)?;
    let bytes = match read_record(&record_dir.join("result"), 1024) {
        Err(UpgradeStoreError::Io(error)) if error.kind() == io::ErrorKind::NotFound => {
            return Ok(None);
        }
        result => result?,
    };
    let OperationPieces::Complete {
        intent,
        state: marker,
    } = read_operation_pieces(record_dir)?
    else {
        return Err(UpgradeStoreError::Unsafe(
            "durable result has no committed operation",
        ));
    };
    if intent.operation_id != candidate {
        return Err(UpgradeStoreError::Unsafe(
            "durable intent operation identity does not match its directory",
        ));
    }
    let lines = decode_record_lines(&bytes, 7)?;
    expect_line(&lines[0], "schema", &RECORD_SCHEMA_VERSION.to_string())?;
    let state = OperationState::parse(parse_line_value(&lines[1], "state")?.as_bytes())?;
    let operation_id = parse_line_uuid(&lines[2], "operation_id")?;
    if operation_id != candidate {
        return Err(UpgradeStoreError::Unsafe(
            "durable result operation identity does not match its directory",
        ));
    }
    let target_version = parse_line_value(&lines[3], "target_version")?;
    let package_sha256 = parse_line_digest(&lines[4], "package_sha256")?;
    if target_version != intent.target_version || package_sha256 != intent.package_sha256 {
        return Err(UpgradeStoreError::Unsafe(
            "durable result release identity does not match its intent",
        ));
    }
    let completed_unix = parse_line_value(&lines[5], "completed_unix")?
        .parse::<u64>()
        .map_err(|_| UpgradeStoreError::Unsafe("durable result completion time malformed"))?;
    let detail = parse_line_value(&lines[6], "detail")?;
    if !state.is_terminal() || (marker.is_terminal() && state != marker) {
        return Err(UpgradeStoreError::Unsafe(
            "durable result has an invalid or conflicting terminal state",
        ));
    }
    if completed_unix == 0 || completed_unix.checked_mul(1000).is_none() {
        return Err(UpgradeStoreError::Unsafe(
            "durable result completion time malformed",
        ));
    }
    let result_sha256 = Sha256::digest(&bytes).into();
    Ok(Some(DurableUpgradeResult {
        operation_id,
        state,
        target_version,
        package_sha256,
        completed_unix,
        detail,
        result_sha256,
    }))
}
