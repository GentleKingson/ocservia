//! Stable session framing shared by transportd and the Agent.

/// Frame kind for an artifact fetch request on an Agent session stream.
pub const ARTIFACT_FETCH_FRAME: u32 = 1 << 31;
/// Frame kind for an artifact consumption request on an Agent session stream.
pub const ARTIFACT_CONSUME_FRAME: u32 = 3 << 30;
