use std::env;
use std::io;
use std::path::PathBuf;

use ocservia_contracts::generated::ocserv::platform::transport::v1::transport_service_server::TransportServiceServer;
use ocservia_contracts::uds::{authenticate_peer, bind_socket, remove_socket};
use ocservia_transportd_stub::StubService;
use tokio_stream::StreamExt;
use tokio_stream::wrappers::UnixListenerStream;
use tonic::transport::Server;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let config = parse_args()?;
    let (listener, socket_identity) = bind_socket(&config.socket)?;
    let service = StubService::new(config.queue_capacity);
    let (health_reporter, health_service) = tonic_health::server::health_reporter();
    health_reporter
        .set_serving::<TransportServiceServer<StubService>>()
        .await;

    let control_plane_uid = config.control_plane_uid;
    let incoming =
        UnixListenerStream::new(listener).filter_map(move |connection| match connection {
            Ok(stream) => authenticate_peer(&stream, control_plane_uid)
                .ok()
                .map(|()| Ok(stream)),
            Err(error) => Some(Err(error)),
        });
    let result = Server::builder()
        .add_service(health_service)
        .add_service(TransportServiceServer::new(service))
        .serve_with_incoming_shutdown(incoming, ocservia_observability::shutdown_signal())
        .await;
    let socket_result = remove_socket(&config.socket, socket_identity);
    result?;
    socket_result?;
    Ok(())
}

struct Config {
    socket: PathBuf,
    queue_capacity: usize,
    control_plane_uid: u32,
    control_plane_gid: u32,
}

fn parse_args() -> Result<Config, io::Error> {
    let mut config = Config {
        socket: PathBuf::from("/run/ocserv-platform/transportd.sock"),
        queue_capacity: 256,
        control_plane_uid: u32::MAX,
        control_plane_gid: u32::MAX,
    };
    let mut args = env::args().skip(1);
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--socket" => {
                config.socket = PathBuf::from(args.next().ok_or_else(|| {
                    io::Error::new(io::ErrorKind::InvalidInput, "--socket requires a path")
                })?);
            }
            "--queue-capacity" => {
                config.queue_capacity = args
                    .next()
                    .ok_or_else(|| {
                        io::Error::new(
                            io::ErrorKind::InvalidInput,
                            "--queue-capacity requires a value",
                        )
                    })?
                    .parse()
                    .map_err(|_| {
                        io::Error::new(io::ErrorKind::InvalidInput, "invalid --queue-capacity")
                    })?;
            }
            "--control-plane-uid" => {
                config.control_plane_uid = parse_u32(
                    &args.next().ok_or_else(|| {
                        io::Error::new(
                            io::ErrorKind::InvalidInput,
                            "--control-plane-uid requires a value",
                        )
                    })?,
                    "control-plane UID",
                )?;
            }
            "--control-plane-gid" => {
                config.control_plane_gid = parse_u32(
                    &args.next().ok_or_else(|| {
                        io::Error::new(
                            io::ErrorKind::InvalidInput,
                            "--control-plane-gid requires a value",
                        )
                    })?,
                    "control-plane GID",
                )?;
            }
            _ => {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidInput,
                    format!("unknown argument: {arg}"),
                ));
            }
        }
    }
    if !config.socket.is_absolute()
        || config.queue_capacity == 0
        || config.queue_capacity > 4096
        || config.control_plane_uid == u32::MAX
        || config.control_plane_gid == u32::MAX
    {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "socket path must be absolute, peer identity is required, and queue capacity must be 1..4096",
        ));
    }
    Ok(config)
}

fn parse_u32(value: &str, name: &str) -> io::Result<u32> {
    value.parse::<u32>().map_err(|_| {
        io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("{name} must be an unsigned 32-bit integer"),
        )
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use ocservia_test_support::PrivateTempDir;
    use std::os::unix::fs::PermissionsExt;

    fn socket_test_directory() -> PrivateTempDir {
        PrivateTempDir::new("s")
    }

    #[tokio::test]
    async fn bind_socket_requires_private_ancestry() {
        let parent = socket_test_directory();
        let socket = parent.join("s");

        let (listener, identity) = bind_socket(&socket).expect("bind socket");
        let mode = std::fs::metadata(parent.path())
            .expect("inspect test directory")
            .permissions()
            .mode()
            & 0o7777;

        assert_eq!(mode, 0o700);
        drop(listener);
        remove_socket(&socket, identity).expect("remove socket");
    }

    #[tokio::test]
    async fn bind_socket_rejects_client_writable_ancestry() {
        let parent = socket_test_directory();
        std::fs::set_permissions(parent.path(), std::fs::Permissions::from_mode(0o770))
            .expect("set test directory permissions");
        let socket = parent.join("s");
        assert_eq!(
            bind_socket(&socket)
                .expect_err("writable ancestry rejected")
                .kind(),
            io::ErrorKind::PermissionDenied
        );
    }
}
