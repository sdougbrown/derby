#!/usr/bin/env python3
import json
import pathlib
import re
import sys
from urllib.parse import parse_qs, urlsplit

import yaml
from jsonschema import Draft202012Validator, FormatChecker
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


def validate_instance_against_openapi_schema(spec: dict, schema: dict, instance: object, context: str) -> None:
    wrapper = {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "components": spec["components"],
        "allOf": [schema],
    }
    errors = list(Draft202012Validator(wrapper, format_checker=FormatChecker()).iter_errors(instance))
    if errors:
        location = "/".join(str(part) for part in errors[0].absolute_path)
        fail(f"{context} failed OpenAPI schema at {location or '<root>'}: {errors[0].message}")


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


def validate_derby_addendum() -> None:
    directory = ROOT / "derby"
    schema = json.loads((directory / "derby-addendum-v1.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema, format_checker=FormatChecker())
    methods = schema["$defs"]["methods"]
    replies = {method: set() for method, spec in methods.items() if "result" in spec}
    rejected = set()
    notifications = {method for method in methods if method not in replies}
    notifications_seen = {True: set(), False: set()}
    counts = []
    for should_pass, label in [(True, "valid"), (False, "invalid")]:
        path = directory / "fixtures" / f"{label}.ndjson"
        pending = {}
        lines = path.read_text().splitlines()
        if not lines:
            fail(f"empty fixture: {path}")
        for number, line in enumerate(lines, 1):
            frame = json.loads(line)
            location = f"{path}:{number}"
            error = next(validator.iter_errors(frame), None)
            if "method" in frame:
                method = frame["method"]
                if method in notifications:
                    notifications_seen[should_pass].add(method)
                elif method in replies and "id" in frame and frame["id"] not in pending:
                    pending[frame["id"]] = method
                else:
                    fail(f"{location}: unexpected, duplicate or unpaired request method {method!r}")
            else:
                method = pending.pop(frame.get("id"), None)
                if method is None:
                    fail(f"{location}: reply has no paired request")
                outcome = None
                if error is None and "result" in frame:
                    error = next(validator.evolve(schema=methods[method]["result"]).iter_errors(frame["result"]), None)
                    outcome = "result"
                elif error is None:
                    outcome = frame["error"]["data"]["code"]
                    if frame["error"]["code"] == -32000:
                        allowed = validator.evolve(schema=methods[method]["error_code"])
                        error = next(allowed.iter_errors(outcome), None)
                if should_pass:
                    replies[method].add(outcome)
                else:
                    rejected.add(method)
            if should_pass and error is not None:
                fail(f"{location} unexpectedly failed schema: {error.message}")
            if not should_pass and error is None:
                fail(f"{location} unexpectedly passed schema")
        if pending:
            fail(f"{path}: missing replies for {pending}")
        counts.append(len(lines))
    for method, outcomes in replies.items():
        code_def = methods[method]["error_code"]["$ref"].removeprefix("#/$defs/")
        expected = {"result", *schema["$defs"][code_def]["enum"]}
        if not expected <= outcomes or method not in rejected:
            fail(f"{method}: missing valid outcomes {expected - outcomes} or negative exchange")
    for label, seen in notifications_seen.items():
        if seen != notifications:
            fail(f"notification fixture coverage (valid={label}): missing {notifications - seen}")
    print(f"Derby addendum: {counts[0]} valid and {counts[1]} invalid fixture lines")


def validate_derby_blobs() -> None:
    path = ROOT / "derby" / "blobs.openapi.yaml"
    validate_openapi(yaml.safe_load(path.read_text()), base_uri=path.as_uri())


validate_json_schema_fixtures()
validate_openapi_and_fixtures()
validate_derby_addendum()
validate_derby_blobs()
print("contract schemas, OpenAPI, and fixtures ok")
