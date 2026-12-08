use crate::ENROLL_ALPN;
use crate::session::{controller_dial_target, exchange_message, supported_capabilities};
use clap::{CommandFactory as _, Parser, builder::TypedValueParser as _};
use iroh::endpoint::{RelayMode, VarInt, presets};
use iroh::{Endpoint, EndpointId};
use ocservia_agent_protocol::{PrivdResponse, privd_response};
use ocservia_command_authorization::{ControllerCommandKeyring, load_verification_key};
use ocservia_contracts::generated::ocserv::platform::agent::v1::{
    EnrollRequest, EnrollResponse, HandshakeResult, SealedSecretPurpose, SealingKeyDescriptorV1,
};
use ocservia_contracts::relay::{
    load_relay_tls_roots, read_protected_token_file, system_dns_resolver,
    validate_owner_or_root_group_token_file, with_relay_tls_roots,
};
use std::env;
use std::error::Error as _;
use std::ffi::OsString;
use std::io;
use std::path::{Path, PathBuf};
use std::time::SystemTime;
use uuid::Uuid;

pub(super) fn print_version_query() -> bool {
    // The packaging pipeline verifies the binary's embedded release
    // identity before it is shipped, so --version stays a read-only
    // query that works for any caller.
    if std::env::args().any(|argument| argument == "--version") {
        println!(
            "ocservia-agent {}",
            ocservia_contracts::agent_upgrade::release_version()
        );
        return true;
    }
    false
}

/// Fails closed unless every read-only privd snapshot probe succeeded, so an
/// Agent never reports a healthy session against a broken supervisor.
pub(super) fn require_healthy_snapshot(
    observations: Vec<PrivdResponse>,
) -> Result<Vec<PrivdResponse>, Box<dyn std::error::Error + Send + Sync>> {
    let failures = observations
        .iter()
        .filter_map(|response| match &response.result {
            Some(privd_response::Result::Error(error)) => Some(error.detail.as_str()),
            None => Some("missing privd response result"),
            _ => None,
        })
        .collect::<Vec<_>>();
    if !failures.is_empty() {
        return Err(invalid(&format!(
            "privd read-only snapshot failed: {}",
            failures.join("; ")
        ))
        .into());
    }
    tracing::info!(
        observations = observations.len(),
        "initial read-only snapshot collected"
    );
    Ok(observations)
}

pub(super) fn prepare_enrollment_if_requested(config: &Config) -> Result<bool, io::Error> {
    if !config.prepare_enrollment {
        return Ok(false);
    }
    println!("{}", prepare_enrollment(config)?);
    Ok(true)
}

pub(super) async fn run_one_shot_mode(
    config: &Config,
) -> Result<bool, Box<dyn std::error::Error + Send + Sync>> {
    if let Some(token_file) = config.enrollment_token_file.as_deref() {
        enroll_agent(config, token_file).await?;
        return Ok(true);
    }
    Ok(false)
}

pub(super) fn prepare_enrollment(config: &Config) -> Result<String, io::Error> {
    let controller = config
        .controller
        .ok_or_else(|| invalid("--controller is required for enrollment preparation"))?;
    let identity = crate::identity::Identity::provision(&config.identity_dir, controller)?;
    Ok(hex::encode(identity.endpoint_id().as_bytes()))
}

async fn enroll_agent(
    config: &Config,
    token_file: &Path,
) -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
    let controller = config
        .controller
        .ok_or_else(|| invalid("--controller is required for enrollment"))?;
    let environment = config
        .enrollment_environment
        .as_deref()
        .ok_or_else(|| invalid("--enrollment-environment is required"))?;
    let token = read_enrollment_token(token_file)?;
    let identity = crate::identity::Identity::provision(&config.identity_dir, controller)?;
    let endpoint = with_relay_tls_roots(
        Endpoint::builder(presets::N0),
        load_relay_tls_roots(config.relay_ca_file.as_deref())?,
    )
    .secret_key(identity.secret_key().clone())
    .relay_mode(config.relay_mode.clone())
    .clear_address_lookup()
    .dns_resolver(system_dns_resolver())
    .bind()
    .await?;
    let connection = endpoint
        .connect(
            controller_dial_target(controller, &config.relay_mode),
            ENROLL_ALPN,
        )
        .await?;
    let mut request = EnrollRequest {
        token,
        endpoint_id: identity.endpoint_id().as_bytes().to_vec(),
        agent_version: ocservia_contracts::agent_upgrade::release_version().to_owned(),
        os_release: ocservia_agent::read_os_release().await?,
        ocserv_version: "unknown".to_owned(),
        boot_id: ocservia_agent::read_boot_id().await?,
        agent_instance_id: Uuid::now_v7().as_bytes().to_vec(),
        capabilities: supported_capabilities(),
        environment: environment.to_owned(),
        nonce: Uuid::now_v7().as_bytes().to_vec(),
        time: Some(SystemTime::now().into()),
        enrollment_protocol_major: 0,
        enrollment_protocol_minor: 0,
        proof: None,
        sealing_keys: config.sealing_keys.clone(),
    };
    identity.authorize_enrollment(&mut request)?;
    let response: EnrollResponse = exchange_message(&connection, &request, "enrollment").await?;
    let node_id = enrolled_node_id(&response, controller)?;
    println!("{node_id}");
    connection.close(VarInt::from_u32(0), b"enrollment complete");
    endpoint.close().await;
    Ok(())
}

fn enrolled_node_id(response: &EnrollResponse, controller: EndpointId) -> Result<Uuid, io::Error> {
    let node_id = Uuid::from_slice(&response.node_id)
        .map_err(|_| invalid("Controller returned an invalid enrollment node ID"))?;
    if node_id.get_version_num() != 7
        || response.result != HandshakeResult::Accepted as i32
        || response.controller_endpoint_id != controller.to_string()
    {
        return Err(invalid(
            "Controller rejected enrollment or returned a different identity",
        ));
    }
    Ok(node_id)
}

#[derive(Debug)]
pub(super) struct Config {
    pub(super) identity_dir: PathBuf,
    pub(super) journal: PathBuf,
    pub(super) privd_socket: PathBuf,
    pub(super) controller: Option<EndpointId>,
    pub(super) node_id: Option<Uuid>,
    pub(super) probe_only: bool,
    pub(super) relay_mode: RelayMode,
    pub(super) command_verification_key_files: Vec<PathBuf>,
    pub(super) prepare_enrollment: bool,
    pub(super) enrollment_token_file: Option<PathBuf>,
    pub(super) enrollment_environment: Option<String>,
    pub(super) sealing_keys: Vec<SealingKeyDescriptorV1>,
    pub(super) stats_file: Option<PathBuf>,
    pub(super) relay_ca_file: Option<PathBuf>,
}

pub(super) fn load_controller_command_keys(
    config: &Config,
) -> Result<Option<ControllerCommandKeyring>, Box<dyn std::error::Error + Send + Sync>> {
    if config.probe_only || config.prepare_enrollment || config.enrollment_token_file.is_some() {
        return Ok(None);
    }
    if config.command_verification_key_files.is_empty() {
        return Err(invalid("--controller-command-key-file is required").into());
    }
    let expected_owner = rustix::process::geteuid().as_raw();
    let expected_group = rustix::process::getegid().as_raw();
    let keys = config
        .command_verification_key_files
        .iter()
        .map(|path| load_verification_key(path, expected_owner, expected_group))
        .collect::<Result<Vec<_>, _>>()?;
    Ok(Some(ControllerCommandKeyring::new(keys)?))
}

#[derive(Parser)]
#[command(
    no_binary_name = true,
    disable_help_flag = true,
    args_override_self = true
)]
struct Args {
    #[arg(long, default_value = "/var/lib/ocservia-agent/identity", value_parser = path_arg())]
    identity_dir: PathBuf,
    #[arg(long, default_value = "/var/lib/ocservia-agent/agent.db", value_parser = path_arg())]
    journal: PathBuf,
    #[arg(long, default_value = "/run/ocserv-platform/privd.sock", value_parser = path_arg())]
    privd_socket: PathBuf,
    #[arg(long, value_parser = |value: &str| value.parse::<EndpointId>().map_err(|_| invalid("controller EndpointID invalid")))]
    controller: Option<EndpointId>,
    #[arg(long, value_parser = |value: &str| value.parse::<Uuid>().map_err(|_| invalid("node ID invalid")))]
    node_id: Option<Uuid>,
    #[arg(long = "probe-privd-only")]
    probe_only: bool,
    #[arg(long = "controller-command-key-file", value_parser = path_arg())]
    command_verification_key_files: Vec<PathBuf>,
    #[arg(long)]
    prepare_enrollment: bool,
    #[arg(long, value_parser = path_arg())]
    enrollment_token_file: Option<PathBuf>,
    #[arg(long)]
    enrollment_environment: Option<String>,
    #[arg(long)]
    user_password_seal_key_id: Option<String>,
    #[arg(long)]
    user_password_seal_public_key_sha256: Option<String>,
    #[arg(long)]
    p12_password_seal_key_id: Option<String>,
    #[arg(long)]
    p12_password_seal_public_key_sha256: Option<String>,
    #[arg(long, default_value = "disabled")]
    relay_mode: String,
    #[arg(long)]
    relay_url: Option<String>,
    #[arg(long, value_parser = path_arg())]
    relay_token_file: Option<PathBuf>,
    #[arg(long, value_parser = path_arg())]
    stats_file: Option<PathBuf>,
    #[arg(long, value_parser = parse_relay_ca)]
    relay_ca_file: Option<PathBuf>,
}

fn path_arg() -> impl clap::builder::TypedValueParser<Value = PathBuf> {
    clap::builder::StringValueParser::new().map(PathBuf::from)
}

fn parse_relay_ca(value: &str) -> io::Result<PathBuf> {
    let path = PathBuf::from(value);
    if !path.is_absolute() {
        return Err(invalid("--relay-ca-file must be an absolute path"));
    }
    Ok(path)
}

pub(super) fn parse_args() -> Result<Config, io::Error> {
    parse_args_from(env::args_os().skip(1))
}

fn parse_args_from(raw: impl Iterator<Item = impl Into<OsString>>) -> Result<Config, io::Error> {
    let mut invalid_utf8 = None;
    let mut raw = raw.map_while(|arg| {
        arg.into()
            .into_string()
            .map_err(|arg| invalid_utf8 = Some(arg))
            .ok()
    });
    let command = Args::command();
    let mut tokens = Vec::new();
    let mut key_count = 0;
    let mut has_relay_url = false;
    // Parse the complete prefix first so an earlier invalid value wins over a later syntax error.
    let syntax_error = loop {
        let Some(option) = raw.next() else { break None };
        let arg = option.strip_prefix("--").and_then(|name| {
            command
                .get_arguments()
                .find(|arg| arg.get_long() == Some(name))
        });
        let Some(arg) = arg else {
            break Some(invalid("unknown agent argument"));
        };
        if !arg.get_action().takes_values() {
            tokens.push(option);
            continue;
        }
        if option == "--controller-command-key-file" {
            if key_count == 8 {
                break Some(invalid(
                    "at most eight Controller command verification keys are allowed",
                ));
            }
            key_count += 1;
        } else if option == "--relay-url" && std::mem::replace(&mut has_relay_url, true) {
            break Some(invalid("at most one --relay-url is allowed"));
        }
        let Some(value) = raw.next() else {
            break Some(invalid(&format!("{option} requires a value")));
        };
        tokens.push(format!("{option}={value}"));
    };
    let args = Args::try_parse_from(tokens).map_err(|error| {
        invalid(
            &error
                .source()
                .expect("only value parsers can fail")
                .to_string(),
        )
    })?;
    // `env::args` panicked on invalid UTF-8 only if parsing reached that token.
    if let Some(arg) = invalid_utf8 {
        panic!("called `Result::unwrap()` on an `Err` value: {arg:?}");
    }
    if let Some(error) = syntax_error {
        return Err(error);
    }
    let mut config = Config {
        identity_dir: args.identity_dir,
        journal: args.journal,
        privd_socket: args.privd_socket,
        controller: args.controller,
        node_id: args.node_id,
        probe_only: args.probe_only,
        relay_mode: RelayMode::Disabled,
        command_verification_key_files: args.command_verification_key_files,
        prepare_enrollment: args.prepare_enrollment,
        enrollment_token_file: args.enrollment_token_file,
        enrollment_environment: args.enrollment_environment,
        sealing_keys: Vec::new(),
        stats_file: args.stats_file,
        relay_ca_file: args.relay_ca_file,
    };
    let relay_url = args.relay_url.as_deref();
    let relay_token_file = args.relay_token_file.as_deref();
    validate_absolute_paths(&config, relay_token_file)?;
    if config.prepare_enrollment
        && (args.relay_mode != "disabled" || relay_url.is_some() || relay_token_file.is_some())
    {
        return Err(invalid(
            "enrollment preparation does not accept relay configuration",
        ));
    }
    validate_enrollment_mode(&config)?;
    config.sealing_keys = build_sealing_keys(
        &config,
        args.user_password_seal_key_id,
        args.user_password_seal_public_key_sha256,
        args.p12_password_seal_key_id,
        args.p12_password_seal_public_key_sha256,
    )?;
    config.relay_mode = build_relay_mode(&args.relay_mode, relay_url, relay_token_file)?;
    Ok(config)
}

pub(super) fn build_sealing_keys(
    config: &Config,
    user_key_id: Option<String>,
    user_sha256: Option<String>,
    p12_key_id: Option<String>,
    p12_sha256: Option<String>,
) -> io::Result<Vec<SealingKeyDescriptorV1>> {
    if config.probe_only || config.prepare_enrollment {
        if user_key_id.is_some()
            || user_sha256.is_some()
            || p12_key_id.is_some()
            || p12_sha256.is_some()
        {
            return Err(invalid(
                "probe and preparation modes do not accept sealing keys",
            ));
        }
        return Ok(Vec::new());
    }
    let keys = [
        (SealedSecretPurpose::UserPassword, user_key_id, user_sha256),
        (
            SealedSecretPurpose::CertificateP12Password,
            p12_key_id,
            p12_sha256,
        ),
    ]
    .into_iter()
    .map(|(purpose, key_id, digest)| {
        let key_id = key_id.ok_or_else(|| invalid("both password sealing keys are required"))?;
        let digest =
            digest.ok_or_else(|| invalid("both password sealing key fingerprints are required"))?;
        if key_id.is_empty()
            || key_id.len() > 128
            || !key_id
                .bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'_' | b'-'))
            || digest.len() != 64
            || !digest
                .bytes()
                .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
        {
            return Err(invalid("password sealing key descriptor invalid"));
        }
        Ok(SealingKeyDescriptorV1 {
            version: 1,
            purpose: purpose.into(),
            key_id,
            public_key_sha256: hex::decode(digest)
                .map_err(|_| invalid("password sealing key fingerprint invalid"))?,
        })
    })
    .collect::<io::Result<Vec<_>>>()?;
    if keys[0].key_id == keys[1].key_id || keys[0].public_key_sha256 == keys[1].public_key_sha256 {
        return Err(invalid("password sealing keys must be distinct"));
    }
    Ok(keys)
}

fn validate_absolute_paths(config: &Config, relay_token_file: Option<&Path>) -> io::Result<()> {
    if !config.identity_dir.is_absolute()
        || config
            .command_verification_key_files
            .iter()
            .any(|path| !path.is_absolute())
        || relay_token_file.is_some_and(|path| !path.is_absolute())
        || config
            .enrollment_token_file
            .as_ref()
            .is_some_and(|path| !path.is_absolute())
    {
        return Err(invalid(
            "identity, Controller command key, and token paths must be absolute",
        ));
    }
    Ok(())
}

pub(super) fn validate_enrollment_mode(config: &Config) -> Result<(), io::Error> {
    if config.prepare_enrollment
        && (config.controller.is_none()
            || config.enrollment_token_file.is_some()
            || config.enrollment_environment.is_some()
            || config.node_id.is_some()
            || config.probe_only
            || !config.command_verification_key_files.is_empty())
        || config.enrollment_token_file.is_some() != config.enrollment_environment.is_some()
        || config.enrollment_token_file.is_some() && (config.node_id.is_some() || config.probe_only)
        || config.enrollment_environment.as_ref().is_some_and(|value| {
            value.is_empty() || value.len() > 64 || value.chars().any(char::is_whitespace)
        })
    {
        return Err(invalid("enrollment mode arguments are invalid"));
    }
    Ok(())
}

pub(super) fn read_enrollment_token(path: &Path) -> Result<String, io::Error> {
    let expected_owner = rustix::process::geteuid().as_raw();
    let expected_group = rustix::process::getegid().as_raw();
    let token = read_protected_token_file(path, 50, "enrollment token", |file| {
        validate_owner_or_root_group_token_file(
            file,
            expected_owner,
            expected_group,
            "enrollment token",
        )
    })?;
    // The root installation token is never accepted by the Agent. Only its
    // one-way derived obt2_ child may cross this boundary.
    let Some(encoded) = token.strip_prefix("obt2_") else {
        return Err(invalid("enrollment token is invalid"));
    };
    if encoded.len() != 43
        || !encoded
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_'))
    {
        return Err(invalid("enrollment token is invalid"));
    }
    Ok(token)
}

pub(super) fn build_relay_mode(
    mode: &str,
    raw_url: Option<&str>,
    token_file: Option<&Path>,
) -> Result<RelayMode, io::Error> {
    let expected_owner = rustix::process::geteuid().as_raw();
    let expected_group = rustix::process::getegid().as_raw();
    ocservia_contracts::relay::build_relay_mode(mode, raw_url, token_file, |file| {
        validate_owner_or_root_group_token_file(file, expected_owner, expected_group, "relay token")
    })
}

pub(super) fn invalid(detail: &str) -> io::Error {
    io::Error::new(io::ErrorKind::InvalidInput, detail)
}

#[cfg(test)]
mod enrollment_tests {
    use super::*;

    #[test]
    fn only_pinned_controller_activation_completes_enrollment() {
        let controller = iroh::SecretKey::from_bytes(&[7; 32]).public();
        let node = Uuid::now_v7();
        let mut response = EnrollResponse {
            result: HandshakeResult::Accepted as i32,
            node_id: node.as_bytes().to_vec(),
            controller_endpoint_id: controller.to_string(),
        };
        assert_eq!(enrolled_node_id(&response, controller).unwrap(), node);
        response.result = HandshakeResult::PendingApproval as i32;
        assert!(enrolled_node_id(&response, controller).is_err());
        response.result = HandshakeResult::Accepted as i32;
        response.controller_endpoint_id = "00".repeat(32);
        assert!(enrolled_node_id(&response, controller).is_err());
        response.controller_endpoint_id = controller.to_string();
        response.node_id = Uuid::nil().as_bytes().to_vec();
        assert!(enrolled_node_id(&response, controller).is_err());
    }
}
