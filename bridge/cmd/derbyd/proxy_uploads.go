package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/poo/core"
)

const (
	maxSubmissionIDBytes      = 128
	dataUnsupportedAttachment = "unsupported_attachment"
	submissionMethodsPrompt   = "run/prompt"
	submissionMethodsMessage  = "run/message"
)

type uploadBackend interface {
	UploadDigests(blobIDs []string) ([]api.UploadDigest, error)
	ReserveAttempt(api.SubmissionReservationInput) (string, error)
	ReadAttemptUploads(ctx context.Context, attemptID string) ([]api.ResolvedAttachment, error)
	AcceptAttempt(attemptID string, receipt api.SubmissionReceipt) error
	ReleaseAttempt(attemptID string) error
}

type clientUploadAttempt struct {
	attemptID string
	method    string
}

type submissionAttachment struct {
	MediaType string
	Data      base64Bytes
	BlobID    string
	HasData   bool
	HasBlob   bool
	raw       json.RawMessage
}

type base64Bytes []byte

func (b *base64Bytes) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return errors.New("the bytes must be one base64 string")
	}
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return fmt.Errorf("the bytes are not base64: %w", err)
	}
	*b = data
	return nil
}

func (a *submissionAttachment) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("an attachment must be an object")
	}
	var item submissionAttachment
	var source, media bool
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return errors.New("an attachment must be an object")
		}
		switch key {
		case "media_type":
			if media || dec.Decode(&item.MediaType) != nil {
				return errors.New("media_type must be one string")
			}
			media = true
		case "data", "blob_id":
			if source {
				return errors.New("an attachment takes only one of data or blob_id")
			}
			source = true
			if key == "data" {
				if err := dec.Decode(&item.Data); err != nil {
					return err
				}
				item.HasData = true
			} else if dec.Decode(&item.BlobID) != nil || strings.TrimSpace(item.BlobID) == "" {
				return errors.New("blob_id must be a nonblank string")
			} else {
				item.HasBlob = true
			}
		default:
			return errors.New("unknown attachment field")
		}
	}
	if !source {
		return errors.New("an attachment requires data or blob_id")
	}
	item.raw = append(json.RawMessage(nil), raw...)
	*a = item
	return nil
}

type submissionDelivered struct {
	MessageID string `json:"message_id"`
	UpToChars int    `json:"upto_chars"`
}

type submissionParams struct {
	SubmissionID string                 `json:"submission_id"`
	SessionID    string                 `json:"session_id"`
	Text         string                 `json:"text"`
	Attachments  []submissionAttachment `json:"attachments"`
	Mode         string                 `json:"mode"`
	Delivered    *submissionDelivered   `json:"delivered"`
}

type canonicalAttachment struct {
	MediaType string `json:"media_type"`
	SHA256    string `json:"sha256"`
}

type canonicalDelivered struct {
	MessageID string `json:"message_id"`
	UpToChars int    `json:"upto_chars"`
}

type canonicalSubmissionParams struct {
	SubmissionID string                `json:"submission_id,omitempty"`
	SessionID    string                `json:"session_id"`
	Text         string                `json:"text"`
	Attachments  []canonicalAttachment `json:"attachments,omitempty"`
	Mode         string                `json:"mode,omitempty"`
	Delivered    *canonicalDelivered   `json:"delivered,omitempty"`
}

type preparedSubmission struct {
	attemptID string
	params    submissionParams
	resolved  []api.ResolvedAttachment
}

func isSubmissionMethod(method string) bool {
	return method == submissionMethodsPrompt || method == submissionMethodsMessage
}

func attachmentsContainBlobRef(rawParams json.RawMessage) bool {
	if len(rawParams) == 0 || isJSONNull(rawParams) {
		return false
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return false
	}
	rawAttachments, ok := params["attachments"]
	if !ok || isJSONNull(rawAttachments) {
		return false
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rawAttachments, &items); err != nil {
		return false
	}
	for _, item := range items {
		if isJSONNull(item) {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			continue
		}
		if _, ok := fields["blob_id"]; ok {
			return true
		}
	}
	return false
}

func (c *proxyConn) dispatchUpload(env rpcEnvelope, _ []byte) error {
	id := append(json.RawMessage(nil), env.ID...)
	prepared, rerr := prepareSubmission(c.ctx, c.p.uploads, env)
	if rerr != nil {
		if len(id) > 0 {
			if err := c.sendError(id, rerr); err != nil {
				c.stop()
			}
		}
		return nil
	}
	if len(id) == 0 {
		rewritten, err := buildRewrittenSubmission(env, nil, prepared.params, prepared.resolved)
		if err != nil {
			c.releaseFailedAttempt(prepared.attemptID)
			return nil
		}
		if err := c.writeUpstream(c.ctx, rewritten); err != nil {
			slog.Debug("proxy: upload notification write failed", "error", err)
		}
		return nil
	}
	mintedKey, mintedRaw := c.mintClientID(id)
	rewritten, err := buildRewrittenSubmission(env, mintedRaw, prepared.params, prepared.resolved)
	if err != nil {
		c.dropClientRequest(mintedKey)
		c.releaseFailedAttempt(prepared.attemptID)
		if err := c.sendError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err)); err != nil {
			c.stop()
		}
		return nil
	}
	c.setClientUploadAttempt(mintedKey, clientUploadAttempt{attemptID: prepared.attemptID, method: env.Method})
	if err := c.writeUpstream(c.ctx, rewritten); err != nil {
		c.dropClientRequest(mintedKey)
		c.takeClientUploadAttempt(mintedKey)
		if err := c.sendError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err)); err != nil {
			c.stop()
		}
		return nil
	}
	return nil
}

func (c *proxyConn) releaseFailedAttempt(attemptID string) {
	if err := c.p.uploads.ReleaseAttempt(attemptID); err != nil {
		slog.Error("proxy: release upload reservation", "error", err)
	}
}

func (c *proxyConn) settleUploadAttempt(attempt clientUploadAttempt, env rpcEnvelope) {
	if len(env.Error) > 0 && !isJSONNull(env.Error) {
		if confirmedSubmissionRefusal(env.Error) {
			if err := c.p.uploads.ReleaseAttempt(attempt.attemptID); err != nil {
				slog.Error("proxy: release upload reservation", "error", err)
			}
		}
		return
	}
	if len(env.Result) > 0 && !isJSONNull(env.Result) {
		accepted := acceptedSubmissionID(attempt.method, env.Result)
		if accepted == "" {
			return
		}
		var receipt api.SubmissionReceipt
		if attempt.method == submissionMethodsPrompt {
			receipt.RunID = accepted
		} else {
			receipt.InputID = accepted
		}
		if err := c.p.uploads.AcceptAttempt(attempt.attemptID, receipt); err != nil {
			slog.Error("proxy: retain uploads after acceptance", "error", err)
		}
	}
}

type upstreamSubmissionError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type upstreamSubmissionErrorData struct {
	Code string `json:"code"`
}

func confirmedSubmissionRefusal(raw json.RawMessage) bool {
	var rerr upstreamSubmissionError
	if err := json.Unmarshal(raw, &rerr); err != nil {
		return false
	}
	code := ""
	if len(rerr.Data) > 0 && !isJSONNull(rerr.Data) {
		var data upstreamSubmissionErrorData
		if err := json.Unmarshal(rerr.Data, &data); err == nil {
			code = data.Code
		}
	}
	return api.IsSubmissionRefusal(code)
}

func acceptedSubmissionID(method string, result json.RawMessage) string {
	var fields struct {
		RunID   string `json:"run_id"`
		InputID string `json:"input_id"`
	}
	if err := json.Unmarshal(result, &fields); err != nil {
		return ""
	}
	if method == submissionMethodsPrompt {
		return fields.RunID
	}
	return fields.InputID
}

func prepareSubmission(ctx context.Context, uploads uploadBackend, env rpcEnvelope) (*preparedSubmission, *rpcError) {
	if uploads == nil {
		return nil, rpcErrorf(codeInvalidParams, dataUnsupportedAttachment, "this binary does not resolve attachment references")
	}
	method := env.Method
	raw := env.Params
	if rerr := checkSubmissionParams(raw, method); rerr != nil {
		return nil, rerr
	}
	var params submissionParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "%s", err.Error())
	}
	if !validSubmissionID(params.SubmissionID) {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "submission_id must be nonblank and at most %d bytes", maxSubmissionIDBytes)
	}
	if params.Text == "" {
		if method == submissionMethodsPrompt {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the prompt text is required")
		}
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the message text is required")
	}
	if method == submissionMethodsMessage {
		switch params.Mode {
		case "", "steer", "interrupt", "follow_up":
		default:
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the mode must be steer, interrupt or follow_up")
		}
	}
	if params.Delivered != nil {
		if params.Delivered.UpToChars < 0 {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "upto_chars must not be negative")
		}
		if params.Delivered.MessageID == "" {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the message id is required")
		}
	}
	if len(params.Attachments) == 0 {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
	}
	if len(params.Attachments) > core.MaxInputImages {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "too many images in one input")
	}
	if params.SessionID == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
	}
	remaining := int64(core.MaxImageBytes)
	inlineMedia := make([]string, len(params.Attachments))
	blobIDs := make([]string, 0)
	for i, attachment := range params.Attachments {
		if attachment.HasData {
			normalized, err := core.CheckAttachment(core.Attachment{Modality: core.ModalityImage, MediaType: attachment.MediaType, Data: attachment.Data})
			if err != nil {
				return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "%s", err)
			}
			remaining -= int64(len(attachment.Data))
			if remaining <= 0 {
				return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "no room for the referenced images")
			}
			inlineMedia[i] = normalized.MediaType
			continue
		}
		if attachment.MediaType != "" && !core.IsMediaType(core.ModalityImage, attachment.MediaType) {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the attachment does not declare an accepted image type")
		}
		blobIDs = append(blobIDs, attachment.BlobID)
	}
	digests, err := uploads.UploadDigests(blobIDs)
	if err != nil || len(digests) != len(blobIDs) {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
	}
	canonical := make([]canonicalAttachment, len(params.Attachments))
	blobIndex := 0
	for i, attachment := range params.Attachments {
		if attachment.HasData {
			canonical[i] = canonicalAttachment{MediaType: inlineMedia[i], SHA256: sha256Hex(attachment.Data)}
			continue
		}
		digest := digests[blobIndex]
		blobIndex++
		canonical[i] = canonicalAttachment{MediaType: digest.MediaType, SHA256: digest.SHA256}
	}
	mode := params.Mode
	if method == submissionMethodsMessage && mode == "" {
		mode = "steer"
	}
	canonicalParams := canonicalSubmissionParams{
		SubmissionID: params.SubmissionID,
		SessionID:    params.SessionID,
		Text:         params.Text,
		Attachments:  canonical,
		Mode:         mode,
	}
	if params.Delivered != nil {
		canonicalParams.Delivered = &canonicalDelivered{MessageID: params.Delivered.MessageID, UpToChars: params.Delivered.UpToChars}
	}
	canonicalJSON, err := json.Marshal(canonicalParams)
	if err != nil {
		return nil, rpcErrorf(codeInternalError, "internal_error", "the submission could not be encoded: %v", err)
	}
	fingerprint := sha256Hex(canonicalJSON)
	attemptID, err := uploads.ReserveAttempt(api.SubmissionReservationInput{
		SessionID:    params.SessionID,
		SubmissionID: params.SubmissionID,
		Method:       method,
		Fingerprint:  fingerprint,
		BlobIDs:      blobIDs,
	})
	if err != nil {
		if errors.Is(err, api.ErrAttachmentUnavailable) {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
		}
		return nil, rpcErrorf(codeServerError, "service_unavailable", "reserve upload reservation: %v", err)
	}
	resolved, err := uploads.ReadAttemptUploads(ctx, attemptID)
	if err != nil {
		if releaseErr := uploads.ReleaseAttempt(attemptID); releaseErr != nil {
			slog.Error("proxy: release upload reservation after read failure", "error", releaseErr)
		}
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
	}
	if len(resolved) != len(blobIDs) {
		if releaseErr := uploads.ReleaseAttempt(attemptID); releaseErr != nil {
			slog.Error("proxy: release upload reservation after read failure", "error", releaseErr)
		}
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "could not resolve the attachments")
	}
	total := int64(0)
	for _, attachment := range params.Attachments {
		if attachment.HasData {
			total += int64(len(attachment.Data))
		}
	}
	for _, attachment := range resolved {
		total += int64(len(attachment.Data))
	}
	if total > int64(core.MaxImageBytes) {
		if releaseErr := uploads.ReleaseAttempt(attemptID); releaseErr != nil {
			slog.Error("proxy: release upload reservation over byte budget", "error", releaseErr)
		}
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "poo: the attachments are %d bytes in total, larger than the %d a model takes", total, core.MaxImageBytes)
	}
	return &preparedSubmission{
		attemptID: attemptID,
		params:    params,
		resolved:  resolved,
	}, nil
}

func buildRewrittenSubmission(env rpcEnvelope, id json.RawMessage, params submissionParams, resolved []api.ResolvedAttachment) ([]byte, error) {
	resolvedBytes := 0
	for _, attachment := range resolved {
		resolvedBytes += len(attachment.Data)
	}
	base64Bytes := (resolvedBytes + 2) / 3 * 4
	var buf bytes.Buffer
	buf.Grow(len(env.Params) + base64Bytes + 256)
	buf.WriteString(`{"jsonrpc":"2.0"`)
	if len(id) > 0 {
		buf.WriteString(`,"id":`)
		buf.Write(id)
	}
	methodJSON, err := json.Marshal(env.Method)
	if err != nil {
		return nil, err
	}
	buf.WriteString(`,"method":`)
	buf.Write(methodJSON)
	buf.WriteString(`,"params":`)
	if err := writeSubmissionParams(&buf, params, resolved); err != nil {
		return nil, err
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func writeSubmissionParams(buf *bytes.Buffer, params submissionParams, resolved []api.ResolvedAttachment) error {
	buf.WriteByte('{')
	first := true
	writeField := func(name, value string) error {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		nameJSON, err := json.Marshal(name)
		if err != nil {
			return err
		}
		valueJSON, err := json.Marshal(value)
		if err != nil {
			return err
		}
		buf.Write(nameJSON)
		buf.WriteByte(':')
		buf.Write(valueJSON)
		return nil
	}
	if err := writeField("submission_id", params.SubmissionID); err != nil {
		return err
	}
	if err := writeField("session_id", params.SessionID); err != nil {
		return err
	}
	if err := writeField("text", params.Text); err != nil {
		return err
	}
	if !first {
		buf.WriteByte(',')
	}
	first = false
	buf.WriteString(`"attachments":[`)
	blobIndex := 0
	for i, attachment := range params.Attachments {
		if i > 0 {
			buf.WriteByte(',')
		}
		if attachment.HasData {
			buf.Write(attachment.raw)
			continue
		}
		if blobIndex >= len(resolved) {
			return errors.New("resolved attachments do not match the request")
		}
		item := resolved[blobIndex]
		blobIndex++
		mediaTypeJSON, err := json.Marshal(item.MediaType)
		if err != nil {
			return err
		}
		buf.WriteString(`{"media_type":`)
		buf.Write(mediaTypeJSON)
		buf.WriteString(`,"data":"`)
		encoder := base64.NewEncoder(base64.StdEncoding, buf)
		if _, err := encoder.Write(item.Data); err != nil {
			return err
		}
		if err := encoder.Close(); err != nil {
			return err
		}
		buf.WriteString(`"}`)
	}
	buf.WriteByte(']')
	if params.Mode != "" {
		if err := writeField("mode", params.Mode); err != nil {
			return err
		}
	}
	if params.Delivered != nil {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		deliveredJSON, err := json.Marshal(params.Delivered)
		if err != nil {
			return err
		}
		buf.WriteString(`"delivered":`)
		buf.Write(deliveredJSON)
	}
	buf.WriteByte('}')
	return nil
}

func sha256Hex(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func validSubmissionID(id string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= maxSubmissionIDBytes
}

func fieldNullError(path string) *rpcError {
	return rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q is null", path)
}

func unknownFieldError(name string) *rpcError {
	return rpcErrorf(codeInvalidParams, dataUnknownField, "json: unknown field %q", name)
}

func checkSubmissionParams(raw json.RawMessage, method string) *rpcError {
	if len(raw) == 0 {
		return nil
	}
	if isJSONNull(raw) {
		return rpcErrorf(codeInvalidParams, dataInvalidParams, "the params are null")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil
	}
	known := map[string]bool{
		"submission_id": true,
		"session_id":    true,
		"text":          true,
		"attachments":   true,
		"delivered":     true,
	}
	if method == submissionMethodsMessage {
		known["mode"] = true
	}
	for name, value := range fields {
		if !known[name] {
			return unknownFieldError(name)
		}
		if isJSONNull(value) {
			return fieldNullError(name)
		}
		switch name {
		case "attachments":
			if rerr := checkAttachmentsValue(value); rerr != nil {
				return rerr
			}
		case "delivered":
			if rerr := checkDeliveredValue(value); rerr != nil {
				return rerr
			}
		}
	}
	return nil
}

func checkAttachmentsValue(raw json.RawMessage) *rpcError {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	for i, item := range items {
		path := fmt.Sprintf("attachments[%d]", i)
		if isJSONNull(item) {
			return fieldNullError(path)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			continue
		}
		for key, value := range fields {
			switch key {
			case "media_type", "data", "blob_id":
				if isJSONNull(value) {
					return fieldNullError(path + "." + key)
				}
				if key == "data" {
					if rerr := checkBase64Nulls(path+".data", value); rerr != nil {
						return rerr
					}
				}
			default:
				return unknownFieldError(key)
			}
		}
	}
	return nil
}

func checkBase64Nulls(path string, raw json.RawMessage) *rpcError {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	for i, item := range items {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		if isJSONNull(item) {
			return fieldNullError(itemPath)
		}
		if rerr := checkBase64Nulls(itemPath, item); rerr != nil {
			return rerr
		}
	}
	return nil
}

func checkDeliveredValue(raw json.RawMessage) *rpcError {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil
	}
	for key, value := range fields {
		switch key {
		case "message_id", "upto_chars":
			if isJSONNull(value) {
				return fieldNullError("delivered." + key)
			}
		default:
			return unknownFieldError(key)
		}
	}
	return nil
}
