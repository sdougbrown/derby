package contractmatrix

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	APITupleFixturePath      = "contracts/fixtures/api/shared/operation-status-error-matrix.json"
	IdempotencyFixturePath   = "contracts/fixtures/api/shared/idempotency-matrix.json"
	APITupleSchemaVersion    = "derby.operation-status-error-matrix.v1"
	IdempotencySchemaVersion = "derby.idempotency-matrix.v1"
)

type Spec struct {
	Operations []Operation
	ErrorCodes map[string]struct{}
}

type Operation struct {
	ID             string
	HasIdempotency bool
	Responses      []Response
}

type Response struct {
	Status     int
	ErrorCodes []string
}

type APITupleFixture struct {
	SchemaVersion string     `json:"schema_version"`
	Rows          []APITuple `json:"rows"`
}

type APITuple struct {
	OperationID string `json:"operation_id"`
	Status      int    `json:"status"`
	Outcome     string `json:"outcome"`
}

type IdempotencyFixture struct {
	SchemaVersion string            `json:"schema_version"`
	Rows          []IdempotencyCase `json:"rows"`
}

type IdempotencyCase struct {
	OperationID         string `json:"operation_id"`
	Case                string `json:"case"`
	Status              int    `json:"status"`
	Outcome             string `json:"outcome"`
	IdempotencyReplayed bool   `json:"idempotency_replayed"`
}

var idempotencyFirstExecutionStatus = map[string]int{
	"cancelJob": 202,
}

func LoadSpec(path string) (*Spec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseSpec(string(data))
}

func ParseSpec(text string) (*Spec, error) {
	var document map[string]any
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		return nil, fmt.Errorf("parse OpenAPI YAML: %w", err)
	}
	paths, ok := object(document["paths"])
	if !ok || len(paths) == 0 {
		return nil, fmt.Errorf("OpenAPI paths must be a non-empty object")
	}
	errorCodes, err := declaredErrorCodes(document)
	if err != nil {
		return nil, err
	}
	spec := &Spec{ErrorCodes: errorCodes}
	seenOperations := map[string]bool{}
	pathNames := sortedKeys(paths)
	for _, pathName := range pathNames {
		pathItem, ok := object(paths[pathName])
		if !ok {
			return nil, fmt.Errorf("path %s must be an object", pathName)
		}
		for _, method := range []string{"get", "put", "post", "delete", "patch", "head", "options", "trace"} {
			operationMap, exists := object(pathItem[method])
			if !exists {
				continue
			}
			operationID, ok := operationMap["operationId"].(string)
			if !ok || operationID == "" {
				return nil, fmt.Errorf("%s %s missing operationId", strings.ToUpper(method), pathName)
			}
			if seenOperations[operationID] {
				return nil, fmt.Errorf("duplicate operationId %s", operationID)
			}
			seenOperations[operationID] = true
			operation := Operation{ID: operationID, HasIdempotency: hasIdempotencyParameter(pathItem, operationMap)}
			responses, ok := object(operationMap["responses"])
			if !ok || len(responses) == 0 {
				return nil, fmt.Errorf("operation %s must declare responses", operationID)
			}
			for _, statusText := range sortedKeys(responses) {
				status, err := strconv.Atoi(statusText)
				if err != nil || status < 100 || status > 599 {
					return nil, fmt.Errorf("operation %s has unsupported response key %q", operationID, statusText)
				}
				responseMap, ok := object(responses[statusText])
				if !ok {
					return nil, fmt.Errorf("response %s|%d must be an object", operationID, status)
				}
				codes, err := stringSlice(responseMap["x-derby-error-codes"])
				if err != nil {
					return nil, fmt.Errorf("response %s|%d x-derby-error-codes: %w", operationID, status, err)
				}
				response := Response{Status: status, ErrorCodes: codes}
				if err := validateResponse(spec, operationID, response); err != nil {
					return nil, err
				}
				operation.Responses = append(operation.Responses, response)
			}
			spec.Operations = append(spec.Operations, operation)
		}
	}
	if len(spec.Operations) == 0 {
		return nil, fmt.Errorf("OpenAPI contains no operations")
	}
	return spec, nil
}

func validateResponse(spec *Spec, operationID string, response Response) error {
	if response.Status/100 == 2 {
		if len(response.ErrorCodes) > 0 {
			return fmt.Errorf("2xx response %s|%d declared x-derby-error-codes", operationID, response.Status)
		}
		return nil
	}
	if len(response.ErrorCodes) == 0 {
		return fmt.Errorf("non-2xx response %s|%d missing x-derby-error-codes", operationID, response.Status)
	}
	seen := map[string]bool{}
	for _, code := range response.ErrorCodes {
		if _, ok := spec.ErrorCodes[code]; !ok {
			return fmt.Errorf("response %s|%d mapped undeclared ErrorCode %q", operationID, response.Status, code)
		}
		if seen[code] {
			return fmt.Errorf("response %s|%d duplicated error code %q", operationID, response.Status, code)
		}
		seen[code] = true
	}
	return nil
}

func declaredErrorCodes(document map[string]any) (map[string]struct{}, error) {
	components, ok := object(document["components"])
	if !ok {
		return nil, fmt.Errorf("OpenAPI components missing")
	}
	schemas, ok := object(components["schemas"])
	if !ok {
		return nil, fmt.Errorf("OpenAPI component schemas missing")
	}
	errorCode, ok := object(schemas["ErrorCode"])
	if !ok {
		return nil, fmt.Errorf("OpenAPI ErrorCode schema missing")
	}
	values, ok := errorCode["enum"].([]any)
	if !ok || len(values) == 0 {
		return nil, fmt.Errorf("OpenAPI ErrorCode enum missing")
	}
	codes := make(map[string]struct{}, len(values))
	for _, value := range values {
		code, ok := value.(string)
		if !ok || code == "" {
			return nil, fmt.Errorf("OpenAPI ErrorCode enum contains a non-string value")
		}
		codes[code] = struct{}{}
	}
	return codes, nil
}

func hasIdempotencyParameter(pathItem, operation map[string]any) bool {
	for _, container := range []map[string]any{pathItem, operation} {
		parameters, _ := container["parameters"].([]any)
		for _, raw := range parameters {
			parameter, ok := object(raw)
			if ok && parameter["$ref"] == "#/components/parameters/IdempotencyKey" {
				return true
			}
		}
	}
	return false
}

func object(value any) (map[string]any, bool) {
	result, ok := value.(map[string]any)
	return result, ok
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringSlice(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	values, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("must be an array")
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok || text == "" {
			return nil, fmt.Errorf("must contain non-empty strings")
		}
		result = append(result, text)
	}
	return result, nil
}

func BuildAPITupleFixture(spec *Spec) APITupleFixture {
	rows := make([]APITuple, 0)
	for _, op := range spec.Operations {
		for _, response := range op.Responses {
			if response.Status/100 == 2 {
				rows = append(rows, APITuple{OperationID: op.ID, Status: response.Status, Outcome: "success"})
				continue
			}
			for _, code := range response.ErrorCodes {
				rows = append(rows, APITuple{OperationID: op.ID, Status: response.Status, Outcome: code})
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OperationID != rows[j].OperationID {
			return rows[i].OperationID < rows[j].OperationID
		}
		if rows[i].Status != rows[j].Status {
			return rows[i].Status < rows[j].Status
		}
		return rows[i].Outcome < rows[j].Outcome
	})
	return APITupleFixture{SchemaVersion: APITupleSchemaVersion, Rows: rows}
}

func BuildIdempotencyFixture(spec *Spec) (IdempotencyFixture, error) {
	rows := make([]IdempotencyCase, 0)
	for _, op := range spec.Operations {
		if !op.HasIdempotency {
			continue
		}
		firstStatus, err := firstExecutionStatus(op)
		if err != nil {
			return IdempotencyFixture{}, err
		}
		rows = append(rows,
			IdempotencyCase{OperationID: op.ID, Case: "first_execution", Status: firstStatus, Outcome: "success", IdempotencyReplayed: false},
			IdempotencyCase{OperationID: op.ID, Case: "same_key_same_payload_replay", Status: firstStatus, Outcome: "success", IdempotencyReplayed: true},
			IdempotencyCase{OperationID: op.ID, Case: "same_key_different_payload_conflict", Status: 409, Outcome: "idempotency_key_conflict", IdempotencyReplayed: false},
		)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OperationID != rows[j].OperationID {
			return rows[i].OperationID < rows[j].OperationID
		}
		return rows[i].Case < rows[j].Case
	})
	return IdempotencyFixture{SchemaVersion: IdempotencySchemaVersion, Rows: rows}, nil
}

func MarshalFixture(v any) ([]byte, error) {
	return json.MarshalIndent(v, "", "  ")
}

func firstExecutionStatus(op Operation) (int, error) {
	if !hasErrorCode(op, 409, "idempotency_key_conflict") {
		return 0, fmt.Errorf("operation %s is idempotent but 409 is not mapped to idempotency_key_conflict", op.ID)
	}
	if status, ok := idempotencyFirstExecutionStatus[op.ID]; ok {
		if !hasSuccessStatus(op, status) {
			return 0, fmt.Errorf("idempotency status override %s=%d does not exist", op.ID, status)
		}
		return status, nil
	}
	status := 0
	for _, response := range op.Responses {
		if response.Status/100 != 2 {
			continue
		}
		if status != 0 {
			return 0, fmt.Errorf("operation %s has multiple success statuses; add an idempotency override", op.ID)
		}
		status = response.Status
	}
	if status == 0 {
		return 0, fmt.Errorf("operation %s has no success status", op.ID)
	}
	return status, nil
}

func hasSuccessStatus(op Operation, status int) bool {
	for _, response := range op.Responses {
		if response.Status == status && response.Status/100 == 2 {
			return true
		}
	}
	return false
}

func hasErrorCode(op Operation, status int, code string) bool {
	for _, response := range op.Responses {
		if response.Status != status {
			continue
		}
		for _, candidate := range response.ErrorCodes {
			if candidate == code {
				return true
			}
		}
	}
	return false
}
