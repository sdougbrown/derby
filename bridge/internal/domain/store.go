package domain

type StoreHeader struct {
	SchemaVersion   string `json:"schema_version"`
	DeploymentID    string `json:"deployment_id"`
	ActivationEpoch int    `json:"activation_epoch"`
	UpdatedAt       string `json:"updated_at"`
}

func (h StoreHeader) Validate(expectedSchema string) error {
	return FirstError(
		ValidateSchemaVersion("schema_version", h.SchemaVersion, expectedSchema),
		ValidatePrefixedID("deployment_id", h.DeploymentID, "dep"),
		ValidateEpoch("activation_epoch", h.ActivationEpoch),
		ValidateTimestamp("updated_at", h.UpdatedAt),
	)
}
