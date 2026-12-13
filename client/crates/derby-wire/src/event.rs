use crate::{WireError, poo};
use serde_json::Value;

macro_rules! events {
    ($($tag:literal => $variant:ident($ty:ident),)*) => {
        /// An event notification dispatched on `params.type`.
        #[derive(Debug, PartialEq)]
        pub enum Event {
            $($variant(poo::$ty),)*
            Unknown(Value),
        }

        impl Event {
            /// The routing key and opening-local sequence, including for future event kinds.
            pub fn position(&self) -> Option<(&str, i64)> {
                match self {
                    $(Self::$variant(event) => Some((&event.session_id, event.seq)),)*
                    Self::Unknown(params) => Some((
                        params.get("session_id")?.as_str()?,
                        params.get("seq")?.as_i64()?,
                    )),
                }
            }

            pub(crate) fn decode(params: Option<Value>) -> Result<Self, WireError> {
                let params = params.ok_or(WireError::InvalidMessage("missing event params"))?;
                let tag = params.get("type").and_then(Value::as_str)
                    .ok_or(WireError::InvalidMessage("expected a string event type"))?;
                Ok(match tag {
                    $($tag => Self::$variant(serde_json::from_value(params)?),)*
                    _ => Self::Unknown(params),
                })
            }
        }
    };
}

events! {
    "compaction.ended" => CompactionEnded(CompactionEndedEvent),
    "compaction.started" => CompactionStarted(CompactionStartedEvent),
    "decision" => Decision(DecisionEvent),
    "feed.ended" => FeedEnded(FeedEndedEvent),
    "feed.started" => FeedStarted(FeedStartedEvent),
    "input.delivered" => InputDelivered(InputDeliveredEvent),
    "input.dropped" => InputDropped(InputDroppedEvent),
    "input.held" => InputHeld(InputHeldEvent),
    "input.queued" => InputQueued(InputQueuedEvent),
    "job.ended" => JobEnded(JobEndedEvent),
    "job.started" => JobStarted(JobStartedEvent),
    "message.delta" => MessageDelta(MessageDeltaEvent),
    "model.output_limit" => ModelOutputLimit(ModelOutputLimitEvent),
    "permission.answered" => PermissionAnswered(PermissionAnsweredEvent),
    "permission.asked" => PermissionAsked(PermissionAskedEvent),
    "provider.retry" => ProviderRetry(ProviderRetryEvent),
    "run.settled" => RunSettled(RunSettledEvent),
    "run.settling" => RunSettling(RunSettlingEvent),
    "run.started" => RunStarted(RunStartedEvent),
    "session.models_changed" => SessionModelsChanged(SessionModelsChangedEvent),
    "session.renamed" => SessionRenamed(SessionRenamedEvent),
    "tool.call" => ToolCall(ToolCallEvent),
    "tool.result" => ToolResult(ToolResultEvent),
    "turn.ended" => TurnEnded(TurnEndedEvent),
    "turn.interrupted" => TurnInterrupted(TurnInterruptedEvent),
    "turn.started" => TurnStarted(TurnStartedEvent),
    "usage" => Usage(UsageEvent),
}
