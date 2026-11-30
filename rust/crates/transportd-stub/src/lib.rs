//! Side-effect-free transport stub and bounded multi-node agent simulator.

#![forbid(unsafe_code)]

use std::collections::{HashMap, HashSet, VecDeque};
use std::pin::Pin;
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use ocservia_contracts::decode_strict_command_envelope;
use ocservia_contracts::generated::ocserv::platform::agent::v1::{
    ArtifactPayload, CommandDeliveryMode, SimulationProbe, command_envelope,
};
use ocservia_contracts::generated::ocserv::platform::transport::v1::{
    CloseNodeRequest, CloseNodeResponse, ConnectionPath, ConsumeArtifactRequest,
    ConsumeArtifactResponse, FetchArtifactRequest, GetNodeConnectionRequest, NodeConnection,
    SendCommandRequest, SendCommandResponse, TransportEvent, TransportEventType,
    UpdateNodeTrustRequest, UpdateNodeTrustResponse, WatchEventsRequest,
    transport_service_server::TransportService,
};
use ocservia_contracts::traceparent::validate_status as validate_traceparent;
use tokio::sync::{Mutex, Semaphore, mpsc, watch};
use tokio_stream::{Stream, wrappers::ReceiverStream};
use tonic::{Request, Response, Status};
use uuid::Uuid;

const MAX_COMMAND_BYTES: usize = 1024 * 1024;
const MAX_HEARTBEATS: u32 = 32;
const MAX_DELAY: Duration = Duration::from_secs(30);

type EventStream = Pin<Box<dyn Stream<Item = Result<TransportEvent, Status>> + Send>>;

#[derive(Clone)]
pub struct StubService {
    state: Arc<State>,
}

struct State {
    delivery: Mutex<EventState>,
    nodes: Mutex<HashMap<Vec<u8>, ActiveNode>>,
    accepted_commands: Mutex<AcceptedCommands>,
    retention: usize,
    tasks: Arc<Semaphore>,
}

struct EventState {
    retained: VecDeque<TransportEvent>,
    subscribers: Vec<mpsc::Sender<Result<TransportEvent, Status>>>,
}

struct AcceptedCommands {
    keys: HashSet<Vec<u8>>,
}

struct ActiveNode {
    connection: NodeConnection,
    generation: Uuid,
    cancellation: watch::Sender<bool>,
    traceparent: String,
}

impl StubService {
    /// Creates a service with bounded replay and subscriber queues.
    #[must_use]
    pub fn new(queue_capacity: usize) -> Self {
        let capacity = queue_capacity.clamp(1, 4096);
        Self {
            state: Arc::new(State {
                delivery: Mutex::new(EventState {
                    retained: VecDeque::with_capacity(capacity),
                    subscribers: Vec::new(),
                }),
                nodes: Mutex::new(HashMap::new()),
                accepted_commands: Mutex::new(AcceptedCommands {
                    keys: HashSet::with_capacity(capacity),
                }),
                retention: capacity,
                tasks: Arc::new(Semaphore::new(capacity)),
            }),
        }
    }

    async fn publish(&self, event: TransportEvent) {
        let mut state = self.state.delivery.lock().await;
        if state.retained.len() == self.state.retention {
            state.retained.pop_front();
        }
        state.retained.push_back(event.clone());
        let mut index = 0;
        while index < state.subscribers.len() {
            if state.subscribers[index]
                .send(Ok(event.clone()))
                .await
                .is_err()
            {
                state.subscribers.swap_remove(index);
            } else {
                index += 1;
            }
        }
    }

    async fn publish_control(&self, event: TransportEvent) {
        let mut state = self.state.delivery.lock().await;
        if state.retained.len() == self.state.retention {
            state.retained.pop_front();
        }
        state.retained.push_back(event.clone());
        let mut index = 0;
        while index < state.subscribers.len() {
            if state.subscribers[index]
                .try_send(Ok(event.clone()))
                .is_err()
            {
                state.subscribers.swap_remove(index);
            } else {
                index += 1;
            }
        }
    }

    async fn publish_if_active(
        &self,
        node_id: &[u8],
        generation: Uuid,
        event: TransportEvent,
    ) -> bool {
        let mut cancelled = {
            let nodes = self.state.nodes.lock().await;
            let Some(node) = nodes
                .get(node_id)
                .filter(|node| node.generation == generation)
            else {
                return false;
            };
            node.cancellation.subscribe()
        };
        if *cancelled.borrow() {
            return false;
        }
        let mut state = self.state.delivery.lock().await;
        if *cancelled.borrow() {
            return false;
        }
        if state.retained.len() == self.state.retention {
            state.retained.pop_front();
        }
        state.retained.push_back(event.clone());
        let mut index = 0;
        while index < state.subscribers.len() {
            tokio::select! {
                biased;
                result = cancelled.changed() => {
                    if result.is_err() || *cancelled.borrow() {
                        state.subscribers.truncate(index);
                        return false;
                    }
                }
                result = state.subscribers[index].send(Ok(event.clone())) => {
                    if result.is_err() {
                        state.subscribers.swap_remove(index);
                    } else {
                        index += 1;
                    }
                }
            }
        }
        true
    }

    async fn run_probe(self, node_id: Vec<u8>, traceparent: String, probe: SimulationProbe) {
        let delay = Duration::from_millis(u64::from(probe.delay_millis));
        let connected_at = now_timestamp();
        let generation = Uuid::now_v7();
        let (cancellation, mut cancelled) = watch::channel(false);
        self.state.nodes.lock().await.insert(
            node_id.clone(),
            ActiveNode {
                connection: NodeConnection {
                    node_id: node_id.clone(),
                    endpoint_id: simulator_endpoint(&node_id),
                    path: ConnectionPath::Direct.into(),
                    round_trip_time_millis: probe.delay_millis.into(),
                    connected_at: Some(connected_at),
                    agent_instance_id: Uuid::now_v7().as_bytes().to_vec(),
                    path_detail: "stub/direct".to_owned(),
                    last_seen: Some(now_timestamp()),
                    ..NodeConnection::default()
                },
                generation,
                cancellation,
                traceparent: traceparent.clone(),
            },
        );
        if !self
            .publish_if_active(
                &node_id,
                generation,
                new_event(
                    &node_id,
                    TransportEventType::Connected,
                    &traceparent,
                    b"connected".to_vec(),
                ),
            )
            .await
        {
            return;
        }

        for sequence in 0..probe.heartbeat_count.max(1) {
            tokio::select! {
                result = cancelled.changed() => {
                    if result.is_err() || *cancelled.borrow() {
                        return;
                    }
                }
                () = tokio::time::sleep(delay) => {}
            }
            let event = new_event(
                &node_id,
                TransportEventType::Heartbeat,
                &traceparent,
                format!("heartbeat:{sequence}").into_bytes(),
            );
            if !self
                .publish_if_active(&node_id, generation, event.clone())
                .await
            {
                return;
            }
            if probe.duplicate_event && !self.publish_if_active(&node_id, generation, event).await {
                return;
            }
        }

        let (event_type, payload) = if probe.return_error {
            (TransportEventType::Error, b"simulated error".to_vec())
        } else {
            (TransportEventType::SimulationResult, b"completed".to_vec())
        };
        if !self
            .publish_if_active(
                &node_id,
                generation,
                new_event(&node_id, event_type, &traceparent, payload),
            )
            .await
        {
            return;
        }

        if probe.disconnect_after {
            {
                let mut nodes = self.state.nodes.lock().await;
                if nodes
                    .get(&node_id)
                    .is_none_or(|node| node.generation != generation)
                {
                    return;
                }
                nodes.remove(&node_id);
            }
            self.publish(new_event(
                &node_id,
                TransportEventType::Disconnected,
                &traceparent,
                b"simulated disconnect".to_vec(),
            ))
            .await;
        }
    }
}

#[tonic::async_trait]
impl TransportService for StubService {
    type WatchEventsStream = EventStream;

    async fn fetch_artifact(
        &self,
        _request: Request<FetchArtifactRequest>,
    ) -> Result<Response<ArtifactPayload>, Status> {
        Err(Status::unavailable(
            "artifact fetching requires a connected real agent",
        ))
    }

    async fn consume_artifact(
        &self,
        _request: Request<ConsumeArtifactRequest>,
    ) -> Result<Response<ConsumeArtifactResponse>, Status> {
        Err(Status::unavailable(
            "artifact consumption requires a connected real agent",
        ))
    }

    async fn get_node_connection(
        &self,
        request: Request<GetNodeConnectionRequest>,
    ) -> Result<Response<NodeConnection>, Status> {
        let node_id = validate_id(&request.into_inner().node_id, "node_id")?;
        let connection = self
            .state
            .nodes
            .lock()
            .await
            .get(&node_id)
            .map(|node| node.connection.clone())
            .ok_or_else(|| Status::not_found("node is not connected"))?;
        Ok(Response::new(connection))
    }

    async fn send_command(
        &self,
        request: Request<SendCommandRequest>,
    ) -> Result<Response<SendCommandResponse>, Status> {
        let request = request.into_inner();
        let node_id = validate_id(&request.node_id, "node_id")?;
        if request.command_envelope.len() > MAX_COMMAND_BYTES {
            return Err(Status::resource_exhausted("command exceeds 1 MiB"));
        }
        let envelope = decode_strict_command_envelope(request.command_envelope.as_slice())
            .map_err(|_| Status::invalid_argument("invalid or unknown command envelope fields"))?;
        if envelope.node_id != node_id {
            return Err(Status::invalid_argument(
                "command node_id does not match request",
            ));
        }
        validate_traceparent(&envelope.traceparent)?;
        validate_command_times(
            envelope.issued_at.as_ref(),
            envelope.expires_at.as_ref(),
            envelope.delivery_mode == i32::from(CommandDeliveryMode::ReconcileOnly),
        )?;
        if CommandDeliveryMode::try_from(envelope.delivery_mode)
            .unwrap_or(CommandDeliveryMode::Unspecified)
            == CommandDeliveryMode::Unspecified
        {
            return Err(Status::invalid_argument(
                "command delivery mode is required",
            ));
        }
        let idempotency_key = validate_id(&envelope.idempotency_key, "idempotency_key")?;
        let payload = envelope
            .payload
            .ok_or_else(|| Status::invalid_argument("command payload is required"))?;
        let command_envelope::Payload::SimulationProbe(probe) = payload else {
            return Err(Status::unimplemented("stub accepts only simulation probes"));
        };
        if probe.heartbeat_count > MAX_HEARTBEATS
            || Duration::from_millis(u64::from(probe.delay_millis)) > MAX_DELAY
        {
            return Err(Status::invalid_argument("simulation limits exceeded"));
        }
        if envelope.delivery_mode == i32::from(CommandDeliveryMode::ReconcileOnly) {
            // This acknowledges delivery, not the existence of a stored result.
            return Ok(Response::new(SendCommandResponse { accepted: true }));
        }
        let mut accepted = self.state.accepted_commands.lock().await;
        if accepted.keys.contains(&idempotency_key) {
            return Ok(Response::new(SendCommandResponse { accepted: true }));
        }
        if accepted.keys.len() == self.state.retention {
            return Err(Status::resource_exhausted(
                "idempotency capacity reached; restart the development stub",
            ));
        }
        let permit = self
            .state
            .tasks
            .clone()
            .try_acquire_owned()
            .map_err(|_| Status::resource_exhausted("simulator task capacity reached"))?;
        accepted.keys.insert(idempotency_key.clone());
        drop(accepted);
        let service = self.clone();
        tokio::spawn(async move {
            service
                .run_probe(node_id, envelope.traceparent, probe)
                .await;
            drop(permit);
        });
        Ok(Response::new(SendCommandResponse { accepted: true }))
    }

    async fn close_node(
        &self,
        request: Request<CloseNodeRequest>,
    ) -> Result<Response<CloseNodeResponse>, Status> {
        let request = request.into_inner();
        let node_id = validate_id(&request.node_id, "node_id")?;
        if request.reason.len() > MAX_COMMAND_BYTES {
            return Err(Status::resource_exhausted("close reason exceeds 1 MiB"));
        }
        let node = self
            .state
            .nodes
            .lock()
            .await
            .remove(&node_id)
            .ok_or_else(|| Status::not_found("node is not connected"))?;
        node.cancellation.send_replace(true);
        self.publish_control(new_event(
            &node_id,
            TransportEventType::Disconnected,
            &node.traceparent,
            request.reason.into_bytes(),
        ))
        .await;
        Ok(Response::new(CloseNodeResponse {}))
    }

    async fn update_node_trust(
        &self,
        _request: Request<UpdateNodeTrustRequest>,
    ) -> Result<Response<UpdateNodeTrustResponse>, Status> {
        Err(Status::unavailable("trust updates require real transportd"))
    }

    async fn watch_events(
        &self,
        request: Request<WatchEventsRequest>,
    ) -> Result<Response<Self::WatchEventsStream>, Status> {
        let after = request.into_inner().after_event_id;
        if !after.is_empty() {
            validate_id(&after, "after_event_id")?;
        }
        let mut state = self.state.delivery.lock().await;
        state.subscribers.retain(|sender| !sender.is_closed());
        if !after.is_empty() && !state.retained.iter().any(|event| event.event_id == after) {
            return Err(Status::out_of_range("event cursor is outside retention"));
        }
        let backlog: Vec<_> = state
            .retained
            .iter()
            .skip_while(|event| !after.is_empty() && event.event_id != after)
            .skip(usize::from(!after.is_empty()))
            .cloned()
            .collect();
        let (sender, receiver) = mpsc::channel(self.state.retention);
        for event in backlog {
            sender
                .try_send(Ok(event))
                .map_err(|_| Status::internal("retained event queue overflow"))?;
        }
        if state.subscribers.len() == self.state.retention {
            return Err(Status::resource_exhausted(
                "event subscriber capacity reached",
            ));
        }
        state.subscribers.push(sender);
        drop(state);
        Ok(Response::new(Box::pin(ReceiverStream::new(receiver))))
    }
}

fn validate_id(value: &[u8], name: &'static str) -> Result<Vec<u8>, Status> {
    let id = Uuid::from_slice(value)
        .map_err(|_| Status::invalid_argument(format!("{name} must be a 16-byte UUID")))?;
    if id.get_version_num() != 7 {
        return Err(Status::invalid_argument(format!("{name} must be UUIDv7")));
    }
    Ok(value.to_vec())
}

fn validate_command_times(
    issued_at: Option<&prost_types::Timestamp>,
    expires_at: Option<&prost_types::Timestamp>,
    reconcile_only: bool,
) -> Result<(), Status> {
    let issued_at = timestamp_duration(
        issued_at.ok_or_else(|| Status::invalid_argument("issued_at is required"))?,
        "issued_at",
    )?;
    let expires_at = timestamp_duration(
        expires_at.ok_or_else(|| Status::invalid_argument("expires_at is required"))?,
        "expires_at",
    )?;
    if expires_at <= issued_at {
        return Err(Status::invalid_argument("expires_at must follow issued_at"));
    }
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_err(|_| Status::internal("system time precedes the Unix epoch"))?;
    if now >= expires_at && !reconcile_only {
        return Err(Status::deadline_exceeded("command envelope expired"));
    }
    Ok(())
}

fn timestamp_duration(
    timestamp: &prost_types::Timestamp,
    name: &'static str,
) -> Result<Duration, Status> {
    if timestamp.seconds < 0 || !(0..1_000_000_000).contains(&timestamp.nanos) {
        return Err(Status::invalid_argument(format!("invalid {name}")));
    }
    Ok(Duration::new(
        timestamp.seconds.cast_unsigned(),
        timestamp.nanos.cast_unsigned(),
    ))
}

fn new_event(
    node_id: &[u8],
    event_type: TransportEventType,
    traceparent: &str,
    payload: Vec<u8>,
) -> TransportEvent {
    TransportEvent {
        event_id: Uuid::now_v7().as_bytes().to_vec(),
        node_id: node_id.to_vec(),
        r#type: event_type.into(),
        occurred_at: Some(now_timestamp()),
        payload,
        traceparent: traceparent.to_owned(),
        endpoint_id: simulator_endpoint(node_id),
        connection_id: Vec::new(),
        session_epoch: 0,
    }
}

fn simulator_endpoint(node_id: &[u8]) -> Vec<u8> {
    // Keep the 16-byte namespace + UUID encoding in sync with Controller devsim.
    [b"ocservia-devsim/".as_slice(), node_id].concat()
}

fn now_timestamp() -> prost_types::Timestamp {
    SystemTime::now().into()
}

#[cfg(test)]
#[allow(clippy::too_many_lines)]
mod tests;
