//! Durable bounded Agent state and command-journal foundation.

#![forbid(unsafe_code)]

mod telemetry;
#[cfg(test)]
#[allow(clippy::too_many_lines)]
mod tests;

use std::fs::{self, File, OpenOptions};
use std::io;
use std::os::unix::fs::{OpenOptionsExt as _, PermissionsExt as _};
use std::path::Path;
use std::time::Duration;

use rusqlite::{Connection, OpenFlags, OptionalExtension, TransactionBehavior};

pub use crate::telemetry::{OFFLINE_RECOVERY_RETENTION_SECONDS, PendingTelemetry, TelemetryInsert};

const BUSY_TIMEOUT: Duration = Duration::from_secs(5);
const OWNER_FENCE_EPOCH_FLOOR_KEY: &str = "owner_fence_epoch_floor";
const OPEN_FLAGS: OpenFlags = OpenFlags::SQLITE_OPEN_READ_WRITE
    .union(OpenFlags::SQLITE_OPEN_NO_MUTEX)
    .union(OpenFlags::SQLITE_OPEN_NOFOLLOW);

/// SQLite-backed Agent local state.
#[derive(Debug)]
pub struct Journal {
    pub(crate) connection: Connection,
}

/// Persisted command state. A non-terminal state is never guessed to be a failure.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum CommandState {
    Accepted,
    Running,
    Succeeded,
    Failed,
    Unknown,
}

impl CommandState {
    fn as_str(self) -> &'static str {
        match self {
            Self::Accepted => "accepted",
            Self::Running => "running",
            Self::Succeeded => "succeeded",
            Self::Failed => "failed",
            Self::Unknown => "unknown",
        }
    }

    fn parse(value: &str) -> Result<Self, rusqlite::Error> {
        match value {
            "accepted" => Ok(Self::Accepted),
            "running" => Ok(Self::Running),
            "succeeded" => Ok(Self::Succeeded),
            "failed" => Ok(Self::Failed),
            "unknown" => Ok(Self::Unknown),
            _ => Err(rusqlite::Error::InvalidQuery),
        }
    }
}

/// Durable command record returned for duplicate delivery and reconciliation.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct CommandRecord {
    pub idempotency_key: [u8; 16],
    pub command_id: [u8; 16],
    pub payload_sha256: [u8; 32],
    /// Algorithm version that produced `payload_sha256` (0 = legacy, 1 = v1, 2 = v2 canonical).
    pub payload_hash_version: i32,
    pub state: CommandState,
    pub result: Option<Vec<u8>>,
    pub error_code: Option<String>,
    /// Exact encoded root-signed receipt. Agent persists and replays it
    /// without reconstructing any attested field.
    pub privileged_result_proof: Option<Vec<u8>>,
    pub accepted_at: i64,
    pub updated_at: i64,
}

/// Outcome of durably accepting a command.
#[derive(Clone, Debug, Eq, PartialEq)]
pub enum AcceptOutcome {
    Accepted(CommandRecord),
    Replay(CommandRecord),
    PayloadConflict(CommandRecord),
    IdentityConflict(CommandRecord),
}

/// One successfully applied desired-state resource revision.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub struct AppliedResourceRevision<'a> {
    pub resource_type: &'a str,
    pub resource_key: &'a str,
    pub revision: u64,
}

impl Journal {
    /// Opens an owner-controlled database and enforces the required `SQLite` pragmas.
    ///
    /// # Errors
    ///
    /// Returns an error when the database cannot be opened, configured, or migrated.
    pub fn open(path: &Path) -> Result<Self, rusqlite::Error> {
        let metadata = match fs::symlink_metadata(path) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == io::ErrorKind::NotFound => {
                Self::initialize(path)?;
                fs::symlink_metadata(path).map_err(journal_io)?
            }
            Err(error) => return Err(journal_io(error)),
        };
        if !metadata.is_file() || metadata.permissions().mode() & 0o022 != 0 {
            return Err(rusqlite::Error::InvalidPath(path.to_path_buf()));
        }
        let mut connection = Connection::open_with_flags(path, OPEN_FLAGS)?;
        connection.busy_timeout(BUSY_TIMEOUT)?;
        connection.pragma_update(None, "journal_mode", "WAL")?;
        connection.pragma_update(None, "synchronous", "FULL")?;
        connection.pragma_update(None, "foreign_keys", true)?;
        if !connection.query_row(
            "SELECT count(*)=6 FROM sqlite_schema WHERE
             (type='table' AND name IN ('agent_metadata','command_journal',
              'applied_resource_revisions','telemetry_buffer','telemetry_drop_counters'))
             OR (type='index' AND name='command_journal_command_id_unique' AND tbl_name='command_journal')",
            [], |row| row.get::<_, bool>(0),
        )? {
            // Never recreate missing replay, revision or fence state in an existing DB.
            return Err(rusqlite::Error::InvalidQuery);
        }
        retire_synthetic_effects(&mut connection)?;
        Ok(Self { connection })
    }

    fn initialize(path: &Path) -> Result<(), rusqlite::Error> {
        let staged = path.with_file_name(format!(".journal-{}.tmp", uuid::Uuid::now_v7()));
        drop(
            OpenOptions::new()
                .write(true)
                .create_new(true)
                .mode(0o600)
                .open(&staged)
                .map_err(journal_io)?,
        );
        let published = (|| {
            let connection = Connection::open_with_flags(&staged, OPEN_FLAGS)?;
            connection.pragma_update(None, "journal_mode", "DELETE")?;
            connection.pragma_update(None, "synchronous", "FULL")?;
            connection.execute_batch(
            "BEGIN IMMEDIATE;
             CREATE TABLE agent_metadata (
                key TEXT PRIMARY KEY NOT NULL,
                value BLOB NOT NULL,
                CHECK (length(key) BETWEEN 1 AND 64),
                CHECK (length(value) <= 1048576)
             ) STRICT;
             CREATE TABLE command_journal (
                idempotency_key BLOB PRIMARY KEY NOT NULL,
                command_id BLOB NOT NULL,
                payload_sha256 BLOB NOT NULL,
                payload_hash_version INTEGER NOT NULL DEFAULT 0 CHECK (payload_hash_version >= 0),
                state TEXT NOT NULL CHECK (state IN ('accepted','running','succeeded','failed','unknown')),
                result BLOB,
                error_code TEXT CHECK (error_code IS NULL OR length(error_code) BETWEEN 1 AND 128),
                privileged_result_proof BLOB CHECK (privileged_result_proof IS NULL OR length(privileged_result_proof) BETWEEN 1 AND 65536),
                accepted_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL,
                CHECK (length(idempotency_key) = 16),
                CHECK (length(command_id) = 16),
                CHECK (length(payload_sha256) = 32),
                CHECK (result IS NULL OR length(result) <= 1048576)
             ) STRICT;
             CREATE INDEX command_journal_updated_at
                ON command_journal(updated_at);
             CREATE UNIQUE INDEX command_journal_command_id_unique
                ON command_journal(command_id);
             CREATE TABLE telemetry_buffer (
                batch_id BLOB PRIMARY KEY NOT NULL,
                priority INTEGER NOT NULL CHECK (priority BETWEEN 1 AND 4),
                observed_at INTEGER NOT NULL,
                expires_at INTEGER NOT NULL,
                payload BLOB NOT NULL,
                CHECK (length(batch_id) = 16),
                CHECK (length(payload) BETWEEN 1 AND 524288),
                CHECK (expires_at > observed_at)
             ) STRICT;
             CREATE INDEX telemetry_buffer_eviction
                ON telemetry_buffer(priority DESC, observed_at ASC);
             CREATE INDEX telemetry_buffer_expires_idx
                ON telemetry_buffer(expires_at);
             CREATE INDEX telemetry_buffer_observed_idx
                ON telemetry_buffer(observed_at);
             CREATE TABLE telemetry_drop_counters (
                priority INTEGER PRIMARY KEY NOT NULL CHECK (priority BETWEEN 1 AND 4),
                dropped INTEGER NOT NULL DEFAULT 0 CHECK (dropped >= 0)
             ) STRICT;
             CREATE TABLE applied_resource_revisions (
                resource_type TEXT NOT NULL CHECK (resource_type IN ('user','group','config')),
                resource_key TEXT NOT NULL CHECK (length(resource_key) BETWEEN 1 AND 64),
                revision INTEGER NOT NULL CHECK (revision > 0),
                updated_at INTEGER NOT NULL,
                PRIMARY KEY(resource_type,resource_key)
             ) STRICT;
             COMMIT;",
            )?;
            connection.close().map_err(|(_, error)| error)?;
            // Publish the complete database with no replacement of existing evidence.
            match rustix::fs::renameat_with(
                rustix::fs::CWD,
                &staged,
                rustix::fs::CWD,
                path,
                rustix::fs::RenameFlags::NOREPLACE,
            ) {
                Ok(()) => Ok(()),
                Err(rustix::io::Errno::EXIST) => fs::remove_file(&staged).map_err(journal_io),
                Err(error) => Err(journal_io(error.into())),
            }
        })();
        if let Err(error) = published {
            let _ = fs::remove_file(&staged);
            return Err(error);
        }
        let parent = path
            .parent()
            .filter(|parent| !parent.as_os_str().is_empty());
        File::open(parent.unwrap_or_else(|| Path::new(".")))
            .and_then(|directory| directory.sync_all())
            .map_err(journal_io)
    }

    /// Persists `Accepted` before execution, or returns the existing record for a replay.
    ///
    /// # Errors
    ///
    /// Returns a `SQLite` error without allowing the caller to execute a side effect.
    pub fn accept_command(
        &mut self,
        idempotency_key: &[u8; 16],
        command_id: &[u8; 16],
        payload_sha256: &[u8; 32],
        payload_hash_version: i32,
        now: i64,
    ) -> Result<AcceptOutcome, rusqlite::Error> {
        let transaction = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let by_key = query_command(&transaction, idempotency_key)?;
        let by_command = query_command_by_id(&transaction, command_id)?;
        let outcome = match (by_key, by_command) {
            (None, None) => {
                transaction
                    .prepare_cached(
                        "INSERT INTO command_journal(idempotency_key,command_id,payload_sha256,payload_hash_version,state,result,error_code,privileged_result_proof,accepted_at,updated_at) VALUES (?1,?2,?3,?4,'accepted',NULL,NULL,NULL,?5,?5)",
                    )?
                    .execute(rusqlite::params![
                        idempotency_key.as_slice(),
                        command_id.as_slice(),
                        payload_sha256.as_slice(),
                        payload_hash_version,
                        now
                    ])?;
                AcceptOutcome::Accepted(
                    query_command(&transaction, idempotency_key)?
                        .ok_or(rusqlite::Error::QueryReturnedNoRows)?,
                )
            }
            (Some(by_key), Some(by_command))
                if by_key.idempotency_key == by_command.idempotency_key
                    && by_key.command_id == *command_id =>
            {
                if by_key.payload_sha256 == *payload_sha256
                    && by_key.payload_hash_version == payload_hash_version
                {
                    AcceptOutcome::Replay(by_key)
                } else {
                    AcceptOutcome::PayloadConflict(by_key)
                }
            }
            (Some(existing), _) | (_, Some(existing)) => AcceptOutcome::IdentityConflict(existing),
        };
        transaction.commit()?;
        Ok(outcome)
    }

    /// Loads a command record by idempotency key.
    ///
    /// # Errors
    ///
    /// Returns a query error.
    pub fn command(
        &self,
        idempotency_key: &[u8; 16],
    ) -> Result<Option<CommandRecord>, rusqlite::Error> {
        query_command(&self.connection, idempotency_key)
    }

    /// Loads a command record by command identity.
    ///
    /// # Errors
    ///
    /// Returns a query error.
    pub fn command_by_id(
        &self,
        command_id: &[u8; 16],
    ) -> Result<Option<CommandRecord>, rusqlite::Error> {
        query_command_by_id(&self.connection, command_id)
    }

    /// Moves a command to a new state and durably stores its bounded result.
    /// Transitions a command between persisted states while holding the `SQLite`
    /// `idempotency_key`+`state` guard.
    ///
    /// # Errors
    ///
    /// Returns an error for invalid transitions, oversized fields, or `SQLite` failure.
    pub fn transition_command(
        &self,
        idempotency_key: &[u8; 16],
        from: &[CommandState],
        to: CommandState,
        result: Option<&[u8]>,
        error_code: Option<&str>,
        now: i64,
    ) -> Result<CommandRecord, rusqlite::Error> {
        self.transition_command_inner(idempotency_key, from, to, result, error_code, None, now)
    }

    /// Atomically persists a terminal result together with the exact privd proof.
    ///
    /// # Errors
    ///
    /// Rejects missing or oversized proof and every invalid state transition.
    #[allow(clippy::too_many_arguments)]
    pub fn transition_command_attested(
        &self,
        idempotency_key: &[u8; 16],
        from: &[CommandState],
        to: CommandState,
        result: Option<&[u8]>,
        error_code: Option<&str>,
        proof: &[u8],
        now: i64,
    ) -> Result<CommandRecord, rusqlite::Error> {
        if !matches!(to, CommandState::Succeeded | CommandState::Failed)
            || proof.is_empty()
            || proof.len() > 65_536
        {
            return Err(rusqlite::Error::InvalidQuery);
        }
        self.transition_command_inner(
            idempotency_key,
            from,
            to,
            result,
            error_code,
            Some(proof),
            now,
        )
    }

    #[allow(clippy::too_many_arguments)]
    fn transition_command_inner(
        &self,
        idempotency_key: &[u8; 16],
        from: &[CommandState],
        to: CommandState,
        result: Option<&[u8]>,
        error_code: Option<&str>,
        proof: Option<&[u8]>,
        now: i64,
    ) -> Result<CommandRecord, rusqlite::Error> {
        if from.is_empty()
            || result.is_some_and(|value| value.len() > 1024 * 1024)
            || error_code.is_some_and(|value| value.is_empty() || value.len() > 128)
        {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let current = self
            .command(idempotency_key)?
            .ok_or(rusqlite::Error::QueryReturnedNoRows)?;
        if !from.contains(&current.state) {
            return Err(rusqlite::Error::InvalidQuery);
        }
        if let Some(proof) = proof {
            self.connection
                .prepare_cached(
                    "UPDATE command_journal SET state=?2,result=?3,error_code=?4,privileged_result_proof=?5,updated_at=?6 WHERE idempotency_key=?1 AND state=?7",
                )?
                .execute(rusqlite::params![
                    idempotency_key.as_slice(),
                    to.as_str(),
                    result,
                    error_code,
                    proof,
                    now,
                    current.state.as_str()
                ])?;
        } else {
            self.connection
                .prepare_cached(
                    "UPDATE command_journal SET state=?2,result=?3,error_code=?4,updated_at=?5 WHERE idempotency_key=?1 AND state=?6",
                )?
                .execute(rusqlite::params![
                    idempotency_key.as_slice(),
                    to.as_str(),
                    result,
                    error_code,
                    now,
                    current.state.as_str()
                ])?;
        }
        self.command(idempotency_key)?
            .ok_or(rusqlite::Error::QueryReturnedNoRows)
    }

    /// Atomically stores an applied revision, terminal result, and privd proof.
    ///
    /// # Errors
    ///
    /// Rejects invalid identity, revision regression, or receipt persistence failure.
    pub fn complete_external_with_revision_attested(
        &mut self,
        idempotency_key: &[u8; 16],
        command_id: &[u8; 16],
        resource: AppliedResourceRevision<'_>,
        result: &[u8],
        proof: &[u8],
        now: i64,
    ) -> Result<CommandRecord, rusqlite::Error> {
        if !matches!(resource.resource_type, "user" | "group" | "config")
            || resource.resource_key.is_empty()
            || resource.resource_key.len() > 64
            || resource.revision == 0
            || resource.revision > i64::MAX as u64
            || result.len() > 1024 * 1024
            || proof.is_empty()
            || proof.len() > 65_536
        {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let transaction = self
            .connection
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let record = query_command(&transaction, idempotency_key)?
            .ok_or(rusqlite::Error::QueryReturnedNoRows)?;
        if record.command_id != *command_id || record.state != CommandState::Running {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let revision =
            i64::try_from(resource.revision).map_err(|_| rusqlite::Error::InvalidQuery)?;
        transaction
            .prepare_cached(
                "INSERT INTO applied_resource_revisions(resource_type,resource_key,revision,updated_at) VALUES(?1,?2,?3,?4) ON CONFLICT(resource_type,resource_key) DO UPDATE SET revision=excluded.revision,updated_at=excluded.updated_at WHERE excluded.revision >= applied_resource_revisions.revision",
            )?
            .execute(rusqlite::params![
                resource.resource_type,
                resource.resource_key,
                revision,
                now
            ])?;
        let stored: i64 = transaction
            .prepare_cached(
                "SELECT revision FROM applied_resource_revisions WHERE resource_type=?1 AND resource_key=?2",
            )?
            .query_row(
                rusqlite::params![resource.resource_type, resource.resource_key],
                |row| row.get(0),
            )?;
        if stored != revision {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let updated = transaction
            .prepare_cached(
                "UPDATE command_journal SET state='succeeded',result=?3,error_code=NULL,privileged_result_proof=?4,updated_at=?5 WHERE idempotency_key=?1 AND command_id=?2 AND state='running'",
            )?
            .execute(rusqlite::params![
                idempotency_key.as_slice(),
                command_id.as_slice(),
                result,
                proof,
                now
            ])?;
        if updated != 1 {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let completed = query_command(&transaction, idempotency_key)?
            .ok_or(rusqlite::Error::QueryReturnedNoRows)?;
        transaction.commit()?;
        Ok(completed)
    }

    /// Returns the last durably applied revision for one local resource.
    ///
    /// # Errors
    ///
    /// Returns a `SQLite` query error.
    pub fn applied_revision(
        &self,
        resource_type: &str,
        resource_key: &str,
    ) -> Result<Option<u64>, rusqlite::Error> {
        let mut stmt = self.connection.prepare_cached(
            "SELECT revision FROM applied_resource_revisions WHERE resource_type=?1 AND resource_key=?2",
        )?;
        let result = stmt.query_row(rusqlite::params![resource_type, resource_key], |row| {
            row.get::<_, i64>(0)
        });
        match result {
            Ok(value) => u64::try_from(value)
                .map(Some)
                .map_err(|_| rusqlite::Error::InvalidQuery),
            Err(rusqlite::Error::QueryReturnedNoRows) => Ok(None),
            Err(error) => Err(error),
        }
    }

    /// Lists durable applied revisions for one resource type in key order.
    ///
    /// # Errors
    ///
    /// Returns a `SQLite` query error.
    pub fn applied_revisions(
        &self,
        resource_type: &str,
    ) -> Result<Vec<(String, u64)>, rusqlite::Error> {
        if !matches!(resource_type, "user" | "group" | "config") {
            return Err(rusqlite::Error::InvalidQuery);
        }
        let mut statement = self.connection.prepare_cached(
            "SELECT resource_key,revision FROM applied_resource_revisions WHERE resource_type=?1 ORDER BY resource_key",
        )?;
        let rows = statement.query_map([resource_type], |row| {
            let key: String = row.get(0)?;
            let revision: i64 = row.get(1)?;
            Ok((key, revision))
        })?;
        rows.map(|row| {
            let (key, revision) = row?;
            Ok((
                key,
                u64::try_from(revision).map_err(|_| rusqlite::Error::InvalidQuery)?,
            ))
        })
        .collect()
    }

    /// Reads the durable connection-owner fencing epoch floor, or zero when
    /// no fence has been accepted yet.
    ///
    /// # Errors
    ///
    /// Returns a query or decoding error.
    pub fn owner_fence_epoch_floor(&self) -> Result<u64, rusqlite::Error> {
        let value: Option<Vec<u8>> = self
            .connection
            .prepare_cached("SELECT value FROM agent_metadata WHERE key=?1")?
            .query_row([OWNER_FENCE_EPOCH_FLOOR_KEY], |row| row.get(0))
            .optional()?;
        let Some(bytes) = value else {
            return Ok(0);
        };
        bytes
            .try_into()
            .map(u64::from_be_bytes)
            .map_err(|_| rusqlite::Error::InvalidQuery)
    }

    /// Raises the durable fencing epoch floor and returns the resulting
    /// persisted value. The stored value only ever increases, including
    /// across crashes and overlapping database connections, so a restarted
    /// Agent cannot be reset to accept an already-superseded owner epoch.
    ///
    /// # Errors
    ///
    /// Returns a write or decoding error.
    pub fn raise_owner_fence_epoch_floor(&self, epoch: u64) -> Result<u64, rusqlite::Error> {
        let value = epoch.to_be_bytes();
        let persisted: Vec<u8> = self
            .connection
            .prepare_cached(
                "INSERT INTO agent_metadata(key,value) VALUES(?1,?2)
                 ON CONFLICT(key) DO UPDATE SET value=CASE
                     WHEN excluded.value>agent_metadata.value THEN excluded.value
                     ELSE agent_metadata.value
                 END
                 RETURNING value",
            )?
            .query_row(
                rusqlite::params![OWNER_FENCE_EPOCH_FLOOR_KEY, value.as_slice()],
                |row| row.get(0),
            )?;
        persisted
            .try_into()
            .map(u64::from_be_bytes)
            .map_err(|_| rusqlite::Error::InvalidQuery)
    }
}

fn decode_command_row(row: &rusqlite::Row<'_>) -> Result<CommandRecord, rusqlite::Error> {
    Ok(CommandRecord {
        idempotency_key: fixed_blob::<16>(row.get(0)?)?,
        command_id: fixed_blob::<16>(row.get(1)?)?,
        payload_sha256: fixed_blob::<32>(row.get(2)?)?,
        payload_hash_version: row.get(3)?,
        state: CommandState::parse(&row.get::<_, String>(4)?)?,
        result: row.get(5)?,
        error_code: row.get(6)?,
        privileged_result_proof: row.get(7)?,
        accepted_at: row.get(8)?,
        updated_at: row.get(9)?,
    })
}

fn query_command(
    connection: &Connection,
    idempotency_key: &[u8; 16],
) -> Result<Option<CommandRecord>, rusqlite::Error> {
    let mut statement = connection.prepare_cached(
        "SELECT idempotency_key,command_id,payload_sha256,payload_hash_version,state,result,error_code,privileged_result_proof,accepted_at,updated_at FROM command_journal WHERE idempotency_key=?1",
    )?;
    let mut rows = statement.query([idempotency_key.as_slice()])?;
    let Some(row) = rows.next()? else {
        return Ok(None);
    };
    decode_command_row(row).map(Some)
}

fn query_command_by_id(
    connection: &Connection,
    command_id: &[u8; 16],
) -> Result<Option<CommandRecord>, rusqlite::Error> {
    let mut statement = connection.prepare_cached(
        "SELECT idempotency_key,command_id,payload_sha256,payload_hash_version,state,result,error_code,privileged_result_proof,accepted_at,updated_at FROM command_journal WHERE command_id=?1",
    )?;
    let mut rows = statement.query([command_id.as_slice()])?;
    let Some(row) = rows.next()? else {
        return Ok(None);
    };
    decode_command_row(row).map(Some)
}

fn journal_io(error: io::Error) -> rusqlite::Error {
    rusqlite::Error::ToSqlConversionFailure(Box::new(error))
}

fn retire_synthetic_effects(connection: &mut Connection) -> Result<(), rusqlite::Error> {
    let tx = connection.transaction_with_behavior(TransactionBehavior::Immediate)?;
    let (objects, tables): (u8, u8) = tx.query_row(
        "SELECT count(*), count(*) FILTER (WHERE type='table') FROM sqlite_schema
         WHERE name COLLATE NOCASE IN ('synthetic_effects','synthetic_effect_counter')",
        [],
        |row| Ok((row.get(0)?, row.get(1)?)),
    )?;
    if objects == 0 {
        return Ok(());
    }
    // This one-time recovery path already inspects legacy history. Verify
    // the full database before dropping any duplicate evidence.
    let integrity: String = tx.pragma_query_value(None, "integrity_check", |row| row.get(0))?;
    if integrity != "ok" {
        return Err(rusqlite::Error::InvalidQuery);
    }
    // The old executor committed the effect and terminal record atomically.
    // Drop only duplicate evidence; never infer a terminal result or overwrite one.
    if (objects, tables) != (2, 2)
        || !tx.query_row(
            "SELECT (SELECT count(*) FROM synthetic_effect_counter)=1
             AND (SELECT executions FROM synthetic_effect_counter WHERE singleton=1)
               IS (SELECT count(*) FROM synthetic_effects)
             AND NOT EXISTS (
                 SELECT 1 FROM synthetic_effects e
                 LEFT JOIN command_journal j ON j.idempotency_key=e.idempotency_key
                 WHERE j.idempotency_key IS NULL OR j.state<>'succeeded'
                    OR j.payload_sha256 IS NOT e.payload_sha256 OR j.result IS NOT e.result
                    OR j.updated_at IS NOT e.executed_at OR j.error_code IS NOT NULL
                    OR j.privileged_result_proof IS NOT NULL)",
            [],
            |row| row.get::<_, bool>(0),
        )?
    {
        return Err(rusqlite::Error::SqliteFailure(
            rusqlite::ffi::Error::new(rusqlite::ffi::SQLITE_CONSTRAINT),
            Some("ambiguous legacy synthetic effect evidence; preserve the journal for reconciliation".into()),
        ));
    }
    tx.execute_batch("DROP TABLE synthetic_effects; DROP TABLE synthetic_effect_counter;")?;
    tx.commit()
}

fn fixed_blob<const N: usize>(value: Vec<u8>) -> Result<[u8; N], rusqlite::Error> {
    value.try_into().map_err(|_| rusqlite::Error::InvalidQuery)
}
