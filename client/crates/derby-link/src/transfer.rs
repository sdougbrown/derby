use crate::{
    TransferResult,
    upload::{Failure, Metadata},
};

pub(super) const MAX_JSON: usize = 64 * 1024;
pub(super) const MAX_MEDIA: usize = 25 * 1024 * 1024;

pub(super) fn validate(id: &str, prefix: &str) -> TransferResult<()> {
    if id.strip_prefix(prefix).is_some_and(|s| {
        (16..=32).contains(&s.len())
            && s.bytes()
                .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
    }) {
        Ok(())
    } else {
        Err(Failure::Interrupted)
    }
}

pub(super) fn interrupted<E>(_: E) -> Failure {
    Failure::Interrupted
}

pub(super) fn metadata(bytes: &[u8]) -> TransferResult<Metadata> {
    let mut envelope: serde_json::Value = serde_json::from_slice(bytes).map_err(interrupted)?;
    serde_json::from_value(envelope.get_mut("data").ok_or(Failure::Interrupted)?.take())
        .map_err(interrupted)
}

pub(super) fn decode(method: &str, status: u16, bytes: Vec<u8>) -> TransferResult<Vec<u8>> {
    if status == if method == "GET" { 200 } else { 201 } {
        return Ok(bytes);
    }
    let envelope: serde_json::Value = serde_json::from_slice(&bytes).map_err(interrupted)?;
    let code = envelope["error"]["code"]
        .as_str()
        .ok_or(Failure::Interrupted)?
        .to_owned();
    Err(Failure::Server { status, code })
}
