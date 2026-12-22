#!/usr/bin/env python3
import json
import pathlib
import sys
from copy import deepcopy


import yaml
from jsonschema import Draft202012Validator, FormatChecker, ValidationError, validators
from openapi_spec_validator import validate as validate_openapi


ROOT = pathlib.Path(__file__).resolve().parents[1] / "contracts"
HTTP_METHODS = {"get", "put", "post", "delete", "patch", "head", "options", "trace"}


def fail(message: str) -> None:
    print(message, file=sys.stderr)
    raise SystemExit(1)


def validate_config() -> None:
    schema = json.loads((ROOT / "config.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    for label in ("valid", "invalid"):
        paths = sorted((ROOT / "fixtures/config" / label).glob("*.json"))
        if not paths:
            fail(f"no {label} config fixtures")
        for path in paths:
            error = next(validator.iter_errors(json.loads(path.read_text())), None)
            if label == "valid" and error:
                fail(f"{path} unexpectedly failed schema: {error.message}")
            if label == "invalid" and not error:
                fail(f"{path} unexpectedly passed schema")


def validate_poo() -> None:
    directory = ROOT / "poo"
    schema = json.loads((directory / "poo-protocol-v1.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    path = directory / "conformance.ndjson"
    # The pinned capture includes two malformed requests and an upstream
    # compaction.ended event with null side. Check each discrepancy exactly.
    rejected = set()
    for number, line in enumerate(path.read_text().splitlines(), 1):
        frame = json.loads(line)
        if validator.is_valid(frame):
            continue
        rejected.add(number)
        params = frame.get("params")
        if number == 367 and params.get("type") == "compaction.ended" and params["side"] is None:
            del params["side"]
        elif number == 1175 and params.get("not_a_field") is True:
            del params["not_a_field"]
        elif number == 1181 and frame["params"] is None:
            frame["params"] = {"working_dir": "/tmp"}
        else:
            fail(f"{path}:{number}: unexpected schema rejection")
        validator.validate(frame)
    if rejected != {367, 1175, 1181}:
        fail(f"{path}: unexpected schema rejections {rejected}")


def resolve_local_ref(document: dict, value: object) -> object:
    if not isinstance(value, dict) or "$ref" not in value:
        return value
    ref = value["$ref"]
    if not isinstance(ref, str) or not ref.startswith("#/"):
        fail(f"unsupported external OpenAPI reference {ref!r}")
    target: object = document
    for part in ref[2:].split("/"):
        part = part.replace("~1", "/").replace("~0", "~")
        if not isinstance(target, dict) or part not in target:
            fail(f"unresolvable OpenAPI reference {ref}")
        target = target[part]
    if len(value) == 1:
        return target
    if not isinstance(target, dict):
        fail(f"OpenAPI reference with siblings does not target an object: {ref}")
    return {**target, **{key: child for key, child in value.items() if key != "$ref"}}


def max_utf8_bytes(_validator, limit: int, instance: object, _schema):
    if isinstance(instance, str) and len(instance.encode("utf-8")) > limit:
        yield ValidationError(f"string exceeds {limit} UTF-8 bytes")


OpenAPIFixtureValidator = validators.extend(
    Draft202012Validator, {"x-derby-max-utf8-bytes": max_utf8_bytes}
)


def validate_instance_against_openapi_schema(spec: dict, schema: dict, instance: object, context: str, *, valid: bool = True) -> None:
    wrapper = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "components": spec["components"],
        "allOf": [schema],
    }
    errors = list(OpenAPIFixtureValidator(wrapper, format_checker=FormatChecker()).iter_errors(instance))
    if errors and valid:
        location = "/".join(str(part) for part in errors[0].absolute_path)
        fail(f"{context} failed OpenAPI schema at {location or '<root>'}: {errors[0].message}")
    if not errors and not valid:
        fail(f"{context} unexpectedly passed OpenAPI schema")


def operation_index(spec: dict) -> dict[str, tuple[str, str, dict, dict]]:
    result: dict[str, tuple[str, str, dict, dict]] = {}
    for path_template, path_item in spec["paths"].items():
        for method, operation in path_item.items():
            if method not in HTTP_METHODS:
                continue
            operation_id = operation.get("operationId")
            if not operation_id or operation_id in result:
                fail(f"missing or duplicate OpenAPI operationId {operation_id!r}")
            result[operation_id] = (method.upper(), path_template, path_item, operation)
    return result


def validate_required_parameters(spec: dict, path_item: dict, operation: dict, request: dict, query: dict) -> None:
    headers = {key.lower(): value for key, value in request["headers"].items()}
    for parameter in [*path_item.get("parameters", []), *operation.get("parameters", [])]:
        parameter = resolve_local_ref(spec, parameter)
        if not isinstance(parameter, dict) or not parameter.get("required"):
            continue
        location = parameter.get("in")
        name = parameter.get("name")
        if location == "header" and str(name).lower() not in headers:
            fail(f"{operation['operationId']} fixture missing required header {name}")
        if location == "query" and name not in query:
            fail(f"{operation['operationId']} fixture missing required query parameter {name}")


def validate_derby_exchanges(directory: pathlib.Path, schema: dict) -> tuple[int, int, int]:
    validator = Draft202012Validator(schema, format_checker=FormatChecker())
    methods = schema["$defs"]["methods"]
    outcomes = {name: set() for name, spec in methods.items() if "result" in spec}
    notifications = set(methods) - outcomes.keys()
    requests_rejected = set()
    counts = []

    def check(frame, expected, location, error):
        if expected and error is not None:
            raise ValueError(f"{location} unexpectedly failed schema: {error.message}")
        if not expected and error is None:
            raise ValueError(f"{location} unexpectedly passed schema ({frame.get('id', frame.get('method'))})")

    def shape_error(frame, method=None):
        error = next(validator.iter_errors(frame), None)
        if error is not None or method is None:
            return error
        if "result" in frame:
            body = frame["result"]
            spec = methods[method]["result"]
        elif frame["error"]["code"] == -32000:
            body = frame["error"]["data"]["code"]
            spec = methods[method]["error_code"]
        else:
            return None
        return next(validator.evolve(schema=spec).iter_errors(body), None)

    for label in ("valid", "invalid"):
        path = directory / "fixtures" / f"{label}.ndjson"
        lines = [json.loads(line) for line in path.read_text().splitlines()]
        seen_notifications, seen_ids = set(), set()
        index = rejected = 0
        while index < len(lines):
            frame = lines[index]
            method = frame.get("method")
            location = f"{path}:{index + 1}"
            index += 1
            if method in notifications:
                check(frame, label == "valid", location, shape_error(frame))
                if label == "invalid":
                    repaired = deepcopy(frame)
                    repaired["params"].pop("unknown_field")
                    check(repaired, True, location, shape_error(repaired))
                    rejected += 1
                seen_notifications.add(method)
                continue
            request_id = frame.get("id")
            if method not in outcomes or request_id is None or request_id in seen_ids:
                raise ValueError(f"{location}: expected a known request with a unique ID")
            seen_ids.add(request_id)
            if index == len(lines) or lines[index].get("id") != request_id or "method" in lines[index]:
                raise ValueError(f"{location}: expected the paired response next")
            response = lines[index]
            index += 1
            reply_location = f"{path}:{index}"
            error = shape_error(frame)
            reply_error = shape_error(response, method)
            if label == "valid":
                check(frame, True, location, error)
                check(response, True, reply_location, reply_error)
                outcomes[method].add(response.get("error", {}).get("data", {}).get("code", "result"))
                continue
            expected = request_id.rsplit("/", 1)[-1]
            rejected += 1
            if expected == "invalid_reply":
                check(frame, True, location, error)
                check(response, False, reply_location, reply_error)
                continue
            if expected not in ("unknown_field", "invalid_params"):
                raise ValueError(f"{location}: invalid fixture must name the expected refusal")
            check(frame, False, location, error)
            check(response, True, reply_location, reply_error)
            if response.get("error", {}).get("data", {}).get("code") != expected:
                raise ValueError(f"{reply_location}: expected {expected}")
            if expected == "unknown_field":
                repaired = deepcopy(frame)
                repaired["params"].pop("unknown_field")
                check(repaired, True, location, shape_error(repaired))
            requests_rejected.add(method)
        if seen_notifications != notifications:
            raise ValueError(f"{path}: missing notifications {notifications - seen_notifications}")
        counts.append(len(lines))
    for method, seen in outcomes.items():
        code_def = methods[method]["error_code"]["$ref"].removeprefix("#/$defs/")
        expected = {"result", *schema["$defs"][code_def]["enum"]}
        if not expected <= seen or method not in requests_rejected:
            raise ValueError(f"{method}: missing valid outcomes {expected - seen} or malformed request")
    return counts[0], counts[1], rejected


def rejects_permissive_source_entry(directory: pathlib.Path, schema: dict) -> None:
    mutant = deepcopy(schema)
    mutant["$defs"]["SourceEntry"]["additionalProperties"] = True
    try:
        validate_derby_exchanges(directory, mutant)
    except ValueError as error:
        if "unexpectedly passed schema (source.list/extra-entry-field/invalid_reply)" in str(error):
            return
        fail(f"SourceEntry mutation failed for the wrong reason: {error}")
    fail("SourceEntry additionalProperties mutation survived")


def validate_derby_addendum() -> None:
    directory = ROOT / "derby"
    schema = json.loads((directory / "derby-addendum-v1.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    try:
        valid, invalid, rejected = validate_derby_exchanges(directory, schema)
    except ValueError as error:
        fail(str(error))
    rejects_permissive_source_entry(directory, schema)
    print(f"Derby addendum: {valid} valid lines; {rejected} malformed frames among {invalid} negative corpus lines")


def validate_derby_blobs() -> None:
    path = ROOT / "derby" / "blobs.openapi.yaml"
    spec = yaml.safe_load(path.read_text())
    validate_openapi(spec, base_uri=path.as_uri())
    fixture_path = path.parent / "fixtures" / "reserve-mixed-case-media.json"
    fixture = json.loads(fixture_path.read_text())
    method, route, path_item, operation = operation_index(spec)[fixture["operation_id"]]
    request = fixture["request"]
    if (request["method"], request["path"]) != (method, route):
        fail(f"{fixture_path}: wrong reservation route")
    validate_required_parameters(spec, path_item, operation, request, {})
    request_body = fixture["request_body"]
    response = fixture["response"]
    media = "application/json"
    validate_instance_against_openapi_schema(spec, operation["requestBody"]["content"][media]["schema"], request_body, str(fixture_path))
    validate_instance_against_openapi_schema(spec, operation["responses"][str(response["status"])]["content"][media]["schema"], response["body"], str(fixture_path))
    if response["body"]["data"]["media_type"] != request_body["media_type"].strip().lower():
        fail(f"{fixture_path}: reservation must return normalized media_type")

    fixture_path = path.parent / "fixtures" / "upload-submissions.json"
    fixture = json.loads(fixture_path.read_text())
    _, _, _, operation = operation_index(spec)["getUpload"]
    schema = operation["responses"]["200"]["content"][media]["schema"]
    for case in fixture["cases"]:
        upload = fixture["upload"] | case["fields"]
        if case.get("published"):
            upload |= fixture["published"]
        validate_instance_against_openapi_schema(spec, schema, {"data": upload},
                                                 f"{fixture_path}: {case['name']}", valid=case["valid"])


def validate_harness_agy() -> None:
    path = ROOT.parent / "bridge" / "internal" / "harness" / "testdata" / "agy" / "translated.json"
    schema = json.loads((ROOT / "poo" / "poo-protocol-v1.schema.json").read_text())
    Draft202012Validator.check_schema(schema)

    def wrapper(definition: str) -> dict:
        return {
            "$schema": schema.get("$schema", "https://json-schema.org/draft/2020-12/schema"),
            "$defs": schema["$defs"],
            "$ref": f"#/$defs/{definition}",
        }

    event_validator = Draft202012Validator(wrapper("Event"))
    history_validator = Draft202012Validator(wrapper("HistoryItem"))
    document = json.loads(path.read_text())
    fixtures = document.get("fixtures")
    if not isinstance(fixtures, list) or len(fixtures) != 2:
        fail(f"{path}: expected two translated fixtures")
    event_count = history_count = 0
    for fixture in fixtures:
        name = fixture.get("name")
        events = fixture.get("events")
        history = fixture.get("history")
        if not isinstance(events, list) or not events or not isinstance(history, list) or not history:
            fail(f"{path}: {name}: expected non-empty events and history")
        for index, event in enumerate(events):
            error = next(event_validator.iter_errors(event), None)
            if error is not None:
                fail(f"{path}: {name} event {index}: {error.message}")
            event_count += 1
        for index, item in enumerate(history):
            error = next(history_validator.iter_errors(item), None)
            if error is not None:
                fail(f"{path}: {name} history {index}: {error.message}")
            history_count += 1
    mutant = deepcopy(fixtures[0]["events"][0])
    mutant["unknown_field"] = True
    if next(event_validator.iter_errors(mutant), None) is None:
        fail(f"{path}: event schema accepted an unknown field")
    print(f"Harness agy translation: {event_count} events and {history_count} history rows valid")


validate_config()
validate_poo()
validate_derby_addendum()
validate_derby_blobs()
validate_harness_agy()
print("contract schemas, OpenAPI, and fixtures ok")
