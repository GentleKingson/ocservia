use ocservia_contracts::generated::ocserv::platform::agent::v1::{
    CommandEnvelope, SealedSecretPurpose, SealedSecretV1, command_envelope,
};
use prost::Message as _;
use uuid::Uuid;

use crate::{CommandContext, CommandError, MAX_COMMAND_BYTES};

pub(crate) struct ValidatedCommand {
    pub(crate) key: [u8; 16],
    pub(crate) command_id: [u8; 16],
    pub(crate) payload_hash: [u8; 32],
    pub(crate) hash_version: i32,
}

pub(crate) fn validate_command(
    envelope: &CommandEnvelope,
    context: &CommandContext,
) -> Result<ValidatedCommand, CommandError> {
    let encoded_len = envelope.encoded_len();
    if encoded_len == 0 || encoded_len > MAX_COMMAND_BYTES {
        return Err(CommandError::Rejected("command_size_invalid"));
    }
    if context.cancelled {
        return Err(CommandError::Rejected("command_cancelled"));
    }
    if context.authorization_revision == 0
        || envelope.expected_revision != context.authorization_revision
    {
        return Err(CommandError::Rejected("revision_mismatch"));
    }
    if context.session_expires_at_unix_seconds <= context.now_unix_seconds {
        return Err(CommandError::Rejected("session_grant_expired"));
    }
    validate_payload(envelope)?;
    let verified = context
        .command_keys
        .verify_command(envelope, &context.node_id, context.now_unix_seconds)
        .map_err(|error| CommandError::Rejected(error.code()))?;
    let claims = verified.claims();
    if !context.capabilities.contains(&claims.required_capability) {
        return Err(CommandError::Rejected("capability_rejected"));
    }
    if Uuid::from_bytes(claims.idempotency_key).get_version_num() != 7 {
        return Err(CommandError::Rejected("idempotency_key_invalid"));
    }
    if Uuid::from_bytes(claims.command_id).get_version_num() != 7 {
        return Err(CommandError::Rejected("command_id_invalid"));
    }
    Ok(ValidatedCommand {
        key: claims.idempotency_key,
        command_id: claims.command_id,
        payload_hash: claims.semantic_payload_sha256,
        hash_version: envelope.semantic_payload_hash_version,
    })
}

fn validate_payload(envelope: &CommandEnvelope) -> Result<(), CommandError> {
    match envelope.payload.as_ref() {
        Some(command_envelope::Payload::SessionDisconnect(payload)) => {
            validate_session_payload(&payload.session_id, &payload.boot_id)?;
        }
        Some(command_envelope::Payload::SessionTerminate(payload)) => {
            validate_session_payload(&payload.session_id, &payload.boot_id)?;
        }
        Some(command_envelope::Payload::IpBanRemove(payload)) => {
            let canonical = payload
                .ip
                .parse::<std::net::IpAddr>()
                .map_err(|_| CommandError::Rejected("ip_invalid"))?
                .to_string();
            if canonical != payload.ip {
                return Err(CommandError::Rejected("ip_not_canonical"));
            }
        }
        Some(
            command_envelope::Payload::ServiceReload(_)
            | command_envelope::Payload::CompleteConfigPlan(_)
            | command_envelope::Payload::CompleteConfigApply(_)
            | command_envelope::Payload::CertificateRevoke(_),
        ) => {}
        Some(command_envelope::Payload::CertificateCsr(payload)) => {
            if payload.common_name.len() > 253 {
                return Err(CommandError::Rejected("certificate_csr_invalid"));
            }
        }
        Some(command_envelope::Payload::CertificateP12(payload)) => {
            if payload.certificate_id.len() != 16
                || payload.artifact_id.len() != 16
                || payload.certificate_chain_pem.len() < 64
                || payload.certificate_chain_pem.len() > 256 * 1024
                || payload.certificate_version == 0
                || payload.artifact_expires_at.is_none()
            {
                return Err(CommandError::Rejected("certificate_p12_invalid"));
            }
            validate_typed_secret(
                payload.sealed_password_v1.as_ref(),
                SealedSecretPurpose::CertificateP12Password,
            )?;
        }
        Some(command_envelope::Payload::UserCreate(payload)) => {
            validate_name(&payload.username)?;
            validate_sealed_secret(
                payload.sealed_password_v1.as_ref(),
                payload.desired_revision,
            )?;
        }
        Some(command_envelope::Payload::UserDisable(payload)) => {
            validate_name(&payload.username)?;
            validate_revision(payload.desired_revision)?;
        }
        Some(command_envelope::Payload::UserEnable(payload)) => {
            validate_name(&payload.username)?;
            validate_revision(payload.desired_revision)?;
        }
        Some(command_envelope::Payload::UserPasswordRotate(payload)) => {
            validate_name(&payload.username)?;
            validate_sealed_secret(
                payload.sealed_password_v1.as_ref(),
                payload.desired_revision,
            )?;
        }
        Some(command_envelope::Payload::GroupApply(payload)) => {
            validate_name(&payload.group_name)?;
            validate_revision(payload.desired_revision)?;
            if payload.members.len() > ocservia_agent_protocol::MAX_MANAGED_RESOURCES {
                return Err(CommandError::Rejected("group_members_invalid"));
            }
            let mut previous = None;
            for member in &payload.members {
                validate_name(member)?;
                if previous.is_some_and(|value: &String| value >= member) {
                    return Err(CommandError::Rejected("group_members_invalid"));
                }
                previous = Some(member);
            }
        }
        Some(command_envelope::Payload::AgentUpgrade(payload)) => {
            validate_agent_upgrade(payload)?;
        }
        Some(
            command_envelope::Payload::SimulationProbe(_)
            | command_envelope::Payload::SyntheticNoop(_)
            | command_envelope::Payload::SyntheticEcho(_),
        ) => return Err(CommandError::Rejected("payload_retired")),
        _ => return Err(CommandError::Rejected("capability_rejected")),
    }
    Ok(())
}

/// Validates the typed upgrade release identity before any external effect.
/// The same checks are repeated independently by privd after its own
/// Controller-authorization verification.
fn validate_agent_upgrade(
    payload: &ocservia_contracts::generated::ocserv::platform::agent::v1::AgentUpgrade,
) -> Result<(), CommandError> {
    if !ocservia_contracts::agent_upgrade::valid_target_version(&payload.target_version) {
        return Err(CommandError::Rejected("agent_upgrade_version_invalid"));
    }
    if payload.package_sha256.len() != 32 {
        return Err(CommandError::Rejected("agent_upgrade_digest_invalid"));
    }
    if !ocservia_contracts::agent_upgrade::valid_architecture(&payload.architecture) {
        return Err(CommandError::Rejected("agent_upgrade_architecture_invalid"));
    }
    if ocservia_contracts::agent_upgrade::runtime_architecture()
        != Some(payload.architecture.as_str())
    {
        return Err(CommandError::Rejected(
            "agent_upgrade_architecture_mismatch",
        ));
    }
    Ok(())
}

fn validate_session_payload(session_id: &str, boot_id: &str) -> Result<(), CommandError> {
    let parsed = session_id
        .parse::<u64>()
        .map_err(|_| CommandError::Rejected("session_id_invalid"))?;
    if parsed == 0 || parsed.to_string() != session_id {
        return Err(CommandError::Rejected("session_id_invalid"));
    }
    if Uuid::parse_str(boot_id).is_err() {
        return Err(CommandError::Rejected("boot_id_invalid"));
    }
    Ok(())
}

fn validate_name(value: &str) -> Result<(), CommandError> {
    if !ocservia_contracts::unix::is_valid_resource_name(value) {
        return Err(CommandError::Rejected("name_invalid"));
    }
    Ok(())
}

fn validate_revision(value: u64) -> Result<(), CommandError> {
    if value == 0 {
        return Err(CommandError::Rejected("revision_invalid"));
    }
    Ok(())
}
fn validate_sealed_secret(
    secret: Option<&SealedSecretV1>,
    revision: u64,
) -> Result<(), CommandError> {
    validate_revision(revision)?;
    validate_typed_secret(secret, SealedSecretPurpose::UserPassword)
}

fn validate_typed_secret(
    secret: Option<&SealedSecretV1>,
    purpose: SealedSecretPurpose,
) -> Result<(), CommandError> {
    let secret = secret.ok_or(CommandError::Rejected("sealed_secret_invalid"))?;
    if secret.version != 1
        || SealedSecretPurpose::try_from(secret.purpose).ok() != Some(purpose)
        || secret.key_id.is_empty()
        || secret.key_id.len() > 128
        || secret.ciphertext.len() < 32
        || secret.ciphertext.len() > 16 * 1024
    {
        return Err(CommandError::Rejected("sealed_secret_invalid"));
    }
    Ok(())
}
