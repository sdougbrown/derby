#!/usr/bin/env python3
import json
import pathlib
import re
import sys
from copy import deepcopy
from urllib.parse import parse_qs, urlsplit

import yaml
from jsonschema import Draft202012Validator, FormatChecker, ValidationError, validators
from openapi_spec_validator import validate as validate_openapi
from referencing import Registry, Resource

ROOT = pathlib.Path(__file__).resolve().parents[1] / "contracts"
JSON_SCHEMA_CHECKS = [
    ("events.schema.json", "fixtures/events/valid/*.json", True),
    ("events.schema.json", "fixtures/events/invalid/*.json", False),
    ("ui-blocks.schema.json", "fixtures/ui-blocks/valid/*.json", True),
    ("ui-blocks.schema.json", "fixtures/ui-blocks/invalid/*.json", False),
    ("config.schema.json", "fixtures/config/valid/*.json", True),
    ("config.schema.json", "fixtures/config/invalid/*.json", False),
]
RUNTIME_ONLY_INVALID_UI = {"depth-nine.json"}
HTTP_METHODS = {"get", "put", "post", "delete", "patch", "head", "options", "trace"}


def fail(message: str) -> None:
    print(message, file=sys.stderr)
    raise SystemExit(1)


def validate_json_schema_fixtures() -> None:
    schemas = {
        name: json.loads((ROOT / name).read_text())
        for name in ["events.schema.json", "ui-blocks.schema.json", "config.schema.json"]
    }
    registry = Registry().with_resources(
        [(schema["$id"], Resource.from_contents(schema)) for schema in schemas.values()]
    )
    for schema_name, pattern, should_pass in JSON_SCHEMA_CHECKS:
        validator = Draft202012Validator(schemas[schema_name], registry=registry)
        paths = sorted(ROOT.glob(pattern))
        if not paths:
            fail(f"no fixtures matched {pattern}")
        for path in paths:
            instance = json.loads(path.read_text())
            errors = list(validator.iter_errors(instance))
            runtime_only = schema_name == "ui-blocks.schema.json" and path.name in RUNTIME_ONLY_INVALID_UI
            expected_schema_pass = should_pass or runtime_only
            if expected_schema_pass and errors:
                fail(f"{path} unexpectedly failed schema: {errors[0].message}")
            if not expected_schema_pass and not errors:
                fail(f"{path} unexpectedly passed schema")
            if schema_name == "ui-blocks.schema.json" and (should_pass or runtime_only):
                runtime_error = generated_ui_runtime_error(instance)
                if should_pass and runtime_error:
                    fail(f"{path} unexpectedly failed generated-UI runtime limits: {runtime_error}")
                if runtime_only and not runtime_error:
                    fail(f"{path} unexpectedly passed generated-UI runtime limits")


def generated_ui_runtime_error(instance: object) -> str | None:
    serialized = json.dumps(instance, ensure_ascii=False, separators=(",", ":")).encode()
    if len(serialized) > 65_536:
        return "serialized JSON exceeds 65536 bytes"
    node_count = 0

    def walk_strings(value: object) -> str | None:
        if isinstance(value, str) and len(value.encode()) > 8192:
            return "string exceeds 8192 UTF-8 bytes"
        if isinstance(value, dict):
            for child in value.values():
                error = walk_strings(child)
                if error:
                    return error
        if isinstance(value, list):
            for child in value:
                error = walk_strings(child)
                if error:
                    return error
        return None

    def walk_node(node: object, depth: int) -> str | None:
        nonlocal node_count
        if not isinstance(node, dict):
            return "node is not an object"
        node_count += 1
        if depth > 8:
            return "tree depth exceeds 8"
        if node_count > 100:
            return "node count exceeds 100"
        kind = node.get("kind")
        if kind in {"vertical_stack", "horizontal_stack"}:
            for child in node.get("children", []):
                error = walk_node(child, depth + 1)
                if error:
                    return error
        elif kind == "toggle_display":
            return walk_node(node.get("child"), depth + 1)
        return None

    return walk_strings(instance) or walk_node(instance.get("root") if isinstance(instance, dict) else None, 1)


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


def validate_api_fixtures(spec: dict) -> None:
    operations = operation_index(spec)
    for path in sorted(ROOT.glob("fixtures/api/valid/*.json")):
        fixture = json.loads(path.read_text())
        operation_id = fixture.get("operation_id")
        if operation_id not in operations:
            fail(f"{path} references unknown operation {operation_id!r}")
        expected_method, template, path_item, operation = operations[operation_id]
        request = fixture["request"]
        if request.get("method") != expected_method:
            fail(f"{path} uses {request.get('method')} for {operation_id}, expected {expected_method}")
        parsed = urlsplit(request["path"])
        path_pattern = "^" + re.sub(r"\{[^/{}]+\}", r"[^/]+", re.escape(template).replace(r"\{", "{").replace(r"\}", "}")) + "$"
        if not re.match(path_pattern, parsed.path):
            fail(f"{path} request path {parsed.path!r} does not match {template!r}")
        effective_security = operation.get("security", spec.get("security", []))
        headers = {key.lower(): value for key, value in request["headers"].items()}
        if effective_security and not str(headers.get("authorization", "")).startswith("Bearer "):
            fail(f"{path} is missing bearer authorization")
        query = parse_qs(parsed.query, keep_blank_values=True)
        validate_required_parameters(spec, path_item, operation, request, query)

        request_body = fixture.get("request_body")
        request_body_contract = operation.get("requestBody")
        if request_body_contract is None:
            if request_body is not None:
                fail(f"{path} supplies a request body for a bodyless operation")
        else:
            request_body_contract = resolve_local_ref(spec, request_body_contract)
            if request_body_contract.get("required") and request_body is None:
                fail(f"{path} omits a required request body")
            if request_body is not None:
                media = request_body_contract.get("content", {}).get("application/json")
                if not media or "schema" not in media:
                    fail(f"{path} has JSON body but operation lacks application/json schema")
                validate_instance_against_openapi_schema(spec, media["schema"], request_body, f"{path} request_body")

        status = str(fixture["response"]["status"])
        response_contract = operation.get("responses", {}).get(status)
        if response_contract is None:
            fail(f"{path} uses undeclared response status {status}")
        response_contract = resolve_local_ref(spec, response_contract)
        media = response_contract.get("content", {}).get("application/json")
        if not media or "schema" not in media:
            fail(f"{path} response lacks an application/json contract")
        validate_instance_against_openapi_schema(spec, media["schema"], fixture["response"]["body"], f"{path} response.body")


def validate_openapi_and_fixtures() -> None:
    spec = yaml.safe_load((ROOT / "openapi.yaml").read_text())
    validate_openapi(spec, base_uri=(ROOT / "openapi.yaml").as_uri())
    validate_api_fixtures(spec)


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


validate_json_schema_fixtures()
validate_openapi_and_fixtures()
validate_derby_addendum()
validate_derby_blobs()
print("contract schemas, OpenAPI, and fixtures ok")
