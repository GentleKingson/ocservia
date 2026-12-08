//! Generated controller-to-transport and controller-to-agent contracts.
//!
//! Files below `generated` are replaced by `make generate` and must not be
//! edited by hand.

#![forbid(unsafe_code)]

/// Generated Protocol Buffer types.
#[allow(clippy::all, clippy::pedantic)]
pub mod generated;

pub mod agent_upgrade;
pub mod config_profile;
#[cfg(feature = "relay")]
pub mod relay;
pub mod session;
pub mod strict_wire;
pub mod traceparent;
#[cfg(feature = "transport")]
pub mod uds;
pub mod unix;

pub use strict_wire::{
    StrictWireError, decode_strict_command_envelope, validate_strict_command_envelope,
};

impl generated::ocserv::platform::agent::v1::CommandEnvelope {
    /// Classifies payloads executed by privd and bound into root-signed receipts.
    /// This mapping does not authorize execution; each process verifies its own claims.
    #[must_use]
    pub fn privileged_command_kind(
        &self,
    ) -> Option<generated::ocserv::platform::agent::v1::PrivilegedCommandKind> {
        use generated::ocserv::platform::agent::v1::{
            PrivilegedCommandKind as Kind, command_envelope::Payload,
        };

        Some(match self.payload.as_ref()? {
            Payload::SessionDisconnect(_) => Kind::SessionDisconnect,
            Payload::SessionTerminate(_) => Kind::SessionTerminate,
            Payload::IpBanRemove(_) => Kind::IpBanRemove,
            Payload::ServiceReload(_) => Kind::ServiceReload,
            Payload::UserCreate(_) => Kind::UserCreate,
            Payload::UserDisable(_) => Kind::UserDisable,
            Payload::UserEnable(_) => Kind::UserEnable,
            Payload::UserPasswordRotate(_) => Kind::UserPasswordRotate,
            Payload::GroupApply(_) => Kind::GroupApply,
            Payload::CompleteConfigPlan(_) => Kind::ConfigPlan,
            Payload::CompleteConfigApply(_) => Kind::ConfigApply,
            Payload::CertificateCsr(_) => Kind::CertificateCsr,
            Payload::CertificateP12(_) => Kind::CertificateP12,
            Payload::CertificateRevoke(_) => Kind::CertificateRevoke,
            Payload::AgentUpgrade(_) => Kind::AgentUpgrade,
            _ => return None,
        })
    }
}
