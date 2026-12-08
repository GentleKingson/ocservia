//! Local transport with no connected Agents and no fabricated outcomes.

#![forbid(unsafe_code)]

use ocservia_contracts::generated::ocserv::platform::agent::v1::ArtifactPayload;
use ocservia_contracts::generated::ocserv::platform::transport::v1::{
    CloseNodeRequest, CloseNodeResponse, ConsumeArtifactRequest, ConsumeArtifactResponse,
    FetchArtifactRequest, GetNodeConnectionRequest, NodeConnection, SendCommandRequest,
    SendCommandResponse, TransportEvent, UpdateNodeTrustRequest, UpdateNodeTrustResponse,
    WatchEventsRequest, transport_service_server::TransportService,
};
use tonic::{Request, Response, Status};

pub struct StubService;

#[tonic::async_trait]
impl TransportService for StubService {
    type WatchEventsStream = tokio_stream::Pending<Result<TransportEvent, Status>>;

    async fn watch_events(
        &self,
        request: Request<WatchEventsRequest>,
    ) -> Result<Response<Self::WatchEventsStream>, Status> {
        if !request.into_inner().after_event_id.is_empty() {
            return Err(Status::out_of_range("stub has no retained events"));
        }
        Ok(Response::new(tokio_stream::pending()))
    }

    async fn get_node_connection(
        &self,
        _request: Request<GetNodeConnectionRequest>,
    ) -> Result<Response<NodeConnection>, Status> {
        Err(Status::not_found("node is not connected"))
    }

    async fn close_node(
        &self,
        _request: Request<CloseNodeRequest>,
    ) -> Result<Response<CloseNodeResponse>, Status> {
        Err(Status::not_found("node is not connected"))
    }

    async fn send_command(
        &self,
        _request: Request<SendCommandRequest>,
    ) -> Result<Response<SendCommandResponse>, Status> {
        Err(Status::failed_precondition("node is not connected"))
    }

    async fn fetch_artifact(
        &self,
        _request: Request<FetchArtifactRequest>,
    ) -> Result<Response<ArtifactPayload>, Status> {
        Err(Status::unavailable(
            "artifact fetching requires a real agent",
        ))
    }

    async fn consume_artifact(
        &self,
        _request: Request<ConsumeArtifactRequest>,
    ) -> Result<Response<ConsumeArtifactResponse>, Status> {
        Err(Status::unavailable(
            "artifact consumption requires a real agent",
        ))
    }

    async fn update_node_trust(
        &self,
        _request: Request<UpdateNodeTrustRequest>,
    ) -> Result<Response<UpdateNodeTrustResponse>, Status> {
        Err(Status::unavailable("trust updates require real transportd"))
    }
}
