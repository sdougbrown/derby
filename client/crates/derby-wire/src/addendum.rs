use crate::WireError;
use serde_json::Value;
use std::sync::LazyLock;

const SCHEMA: &str = include_str!("../../../../contracts/derby/derby-addendum-v1.schema.json");
static DOCUMENT: LazyLock<Value> =
    LazyLock::new(|| serde_json::from_str(SCHEMA).expect("embedded Derby schema is JSON"));
static VALIDATORS: LazyLock<jsonschema::ValidatorMap> = LazyLock::new(|| {
    jsonschema::draft202012::options()
        .should_validate_formats(true)
        .build_map(&DOCUMENT)
        .expect("embedded Derby schema compiles")
});

// Typify supplies the Rust shapes; the schema also enforces cross-field rules.
pub(crate) fn validate_method(method: &str, field: &str, value: &Value) -> Result<(), WireError> {
    let name = DOCUMENT["$defs"]["methods"][method][field]["$ref"]
        .as_str()
        .and_then(|reference| reference.strip_prefix("#/$defs/"))
        .expect("embedded Derby method has the expected definition");
    validate(name, value)
}

pub(crate) fn validate(name: &str, value: &Value) -> Result<(), WireError> {
    if VALIDATORS
        .get(&format!("#/$defs/{name}"))
        .expect("embedded Derby definition exists")
        .is_valid(value)
    {
        Ok(())
    } else {
        Err(WireError::InvalidMessage(
            "does not match the Derby addendum",
        ))
    }
}
