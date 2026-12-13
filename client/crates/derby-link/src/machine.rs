use crate::{Failure, Refusal, Timing};
use rune_core::machine::{Attempt, Effects, Seq};
use std::time::Duration;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Timer {
    pub(crate) token: Attempt,
    pub due: Duration,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Negotiation {
    retries: u32,
    timer: Timer,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Keepalive {
    Browser,
    Idle(Timer),
    Pong(Timer),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum State {
    Connecting(Negotiation),
    Authenticating(Negotiation),
    Initializing(Negotiation),
    Attaching(Negotiation),
    Attached {
        keepalive: Keepalive,
        retries: u32,
    },
    BackingOff {
        retries: u32,
        timer: Timer,
        cause: Failure,
    },
    Refused {
        reason: Refusal,
    },
    Unsupported {
        received: Option<i64>,
    },
    Stopped,
}

impl State {
    pub fn timer(&self) -> Option<Timer> {
        match *self {
            Self::BackingOff { timer, .. }
            | Self::Attached {
                keepalive: Keepalive::Idle(timer) | Keepalive::Pong(timer),
                ..
            } => Some(timer),
            Self::Connecting(n)
            | Self::Authenticating(n)
            | Self::Initializing(n)
            | Self::Attaching(n) => Some(n.timer),
            _ => None,
        }
    }
}

pub(crate) enum Event {
    Timer(Timer),
    Upgrading,
    Opened,
    Initialized,
    Attached { ping: bool },
    Subscribed,
    Activity,
    Pong([u8; 4]),
    Failed(Failure),
    Stop,
}

pub(crate) enum Effect {
    Dial,
    Initialize,
    Ping([u8; 4]),
    Retire(Failure),
}

fn timer(seq: &mut Seq, due: Duration) -> Timer {
    Timer {
        token: seq.next(),
        due,
    }
}

pub(crate) fn connecting(seq: &mut Seq, retries: u32, now: Duration, timing: &Timing) -> State {
    State::Connecting(Negotiation {
        retries,
        timer: timer(seq, now.saturating_add(timing.handshake)),
    })
}

pub(crate) fn step(
    state: &mut State,
    seq: &mut Seq,
    event: Event,
    now: Duration,
    timing: &Timing,
    random: &mut impl FnMut() -> u64,
) -> Effects<Effect> {
    use Effect::*;
    use Event::*;
    match (&*state, event) {
        (_, Stop) => {
            *state = State::Stopped;
            Effects::one(Retire(Failure::Stopped))
        }
        (_, Timer(t)) if state.timer() != Some(t) || now < t.due => Effects::none(),
        (State::BackingOff { retries, .. }, Timer(_)) => {
            *state = connecting(seq, *retries, now, timing);
            Effects::one(Dial)
        }
        (State::Connecting(n), Upgrading) => {
            *state = State::Authenticating(*n);
            Effects::none()
        }
        (State::Authenticating(n), Opened) => {
            *state = State::Initializing(*n);
            Effects::one(Initialize)
        }
        (State::Initializing(n), Initialized) => {
            *state = State::Attaching(*n);
            Effects::none()
        }
        (State::Attaching(n), Attached { ping }) => {
            let keepalive = if ping {
                Keepalive::Idle(timer(seq, now.saturating_add(timing.idle)))
            } else {
                Keepalive::Browser
            };
            *state = State::Attached {
                keepalive,
                retries: n.retries,
            };
            Effects::none()
        }
        (State::Attaching(_) | State::Attached { .. }, Subscribed) => {
            match state {
                State::Attaching(n) => n.retries = 0,
                State::Attached { retries, .. } => *retries = 0,
                _ => unreachable!(),
            }
            Effects::none()
        }
        (
            State::Attached {
                keepalive: Keepalive::Idle(_),
                retries,
            },
            Activity,
        ) => {
            *state = State::Attached {
                keepalive: Keepalive::Idle(timer(seq, now.saturating_add(timing.idle))),
                retries: *retries,
            };
            Effects::none()
        }
        (
            State::Attached {
                keepalive: Keepalive::Idle(_),
                retries,
            },
            Timer(_),
        ) => {
            let pong = timer(seq, now.saturating_add(timing.pong));
            *state = State::Attached {
                keepalive: Keepalive::Pong(pong),
                retries: *retries,
            };
            Effects::one(Ping(pong.token.0.to_be_bytes()))
        }
        (
            State::Attached {
                keepalive: Keepalive::Pong(t),
                retries,
            },
            Pong(payload),
        ) if payload == t.token.0.to_be_bytes() => {
            *state = State::Attached {
                keepalive: Keepalive::Idle(timer(seq, now.saturating_add(timing.idle))),
                retries: *retries,
            };
            Effects::none()
        }
        (
            State::Attached {
                keepalive: Keepalive::Pong(_),
                ..
            },
            Timer(_),
        ) => step(state, seq, Failed(Failure::MissedPong), now, timing, random),
        (
            State::Connecting(_)
            | State::Authenticating(_)
            | State::Initializing(_)
            | State::Attaching(_),
            Timer(_),
        ) => step(
            state,
            seq,
            Failed(Failure::HandshakeTimeout),
            now,
            timing,
            random,
        ),
        (
            State::Connecting(_)
            | State::Authenticating(_)
            | State::Initializing(_)
            | State::Attaching(_)
            | State::Attached { .. },
            Failed(cause),
        ) => {
            *state = match cause {
                Failure::Refused(ref reason) => State::Refused {
                    reason: reason.clone(),
                },
                Failure::Unsupported { received } => State::Unsupported { received },
                _ => {
                    let retries = match *state {
                        State::Connecting(n)
                        | State::Authenticating(n)
                        | State::Initializing(n)
                        | State::Attaching(n) => n.retries,
                        State::Attached { retries, .. } => retries,
                        _ => unreachable!(),
                    };
                    let ceiling = timing
                        .backoff_base
                        .saturating_mul(1 << retries.min(31))
                        .min(timing.backoff_cap);
                    let nanos = u64::try_from(ceiling.as_nanos()).unwrap_or(u64::MAX);
                    let delay = Duration::from_nanos(
                        ((u128::from(random()) * (u128::from(nanos) + 1)) >> 64) as u64,
                    );
                    State::BackingOff {
                        retries: retries.saturating_add(1),
                        timer: timer(seq, now.saturating_add(delay)),
                        cause: cause.clone(),
                    }
                }
            };
            Effects::one(Retire(cause))
        }
        _ => Effects::none(),
    }
}
