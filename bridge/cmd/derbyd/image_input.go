package main

import (
	"bytes"
	"fmt"
)

const (
	maxInputImages = 10_000
	maxImageBytes  = 5 << 20
)

var imageMediaTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

func imageMediaType(head []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case bytes.HasPrefix(head, []byte("\xff\xd8\xff")):
		return "image/jpeg", true
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif", true
	case len(head) > 12 && bytes.HasPrefix(head, []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp", true
	}
	return "", false
}

func checkImageAttachment(mediaType string, data []byte) (string, error) {
	if len(data) > maxImageBytes {
		return "", fmt.Errorf("the attachment is %d bytes, larger than the %d a model takes", len(data), maxImageBytes)
	}
	media, ok := imageMediaType(data)
	if !ok {
		return "", fmt.Errorf("the bytes are not an image the session reads")
	}
	if mediaType != "" && mediaType != media {
		return "", fmt.Errorf("the image is declared %q, and its bytes are %q", mediaType, media)
	}
	if !imageMediaTypes[media] {
		return "", fmt.Errorf("the bytes are %q, which no provider takes", media)
	}
	return media, nil
}
