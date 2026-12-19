package media

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MoeForge/moego/base64"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type MediaResolver struct {
	GetBase64Data        func(c context.Context, source types.FileSource, reason ...string) (string, string, error)
	DecodeBase64FileData func(base64String string) (string, string, error)
}

var (
	mediaResolverMu sync.RWMutex
	mediaResolver   MediaResolver
)

func SetMediaResolver(resolver MediaResolver) {
	mediaResolverMu.Lock()
	defer mediaResolverMu.Unlock()

	mediaResolver = resolver
}

func ResolveBase64Data(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
	mediaResolverMu.RLock()
	resolver := mediaResolver.GetBase64Data
	mediaResolverMu.RUnlock()
	if resolver == nil {
		return "", "", errors.New("relayconvert media resolver is not configured")
	}
	return resolver(c, source, reason...)
}

func DecodeBase64FileData(base64String string) (string, string, error) {
	mediaResolverMu.RLock()
	resolver := mediaResolver.DecodeBase64FileData
	mediaResolverMu.RUnlock()
	if resolver == nil {
		return "", "", errors.New("relayconvert media resolver is not configured")
	}
	return resolver(base64String)
}

// DefaultResponsesImageDetail is used when the source protocol carries no detail
// hint. Sending the default explicitly also supports strict Responses validators
// that reject input_image parts without detail.
const DefaultResponsesImageDetail = "auto"

// ResponsesImageDetail preserves supported image detail levels and defaults
// missing or unrecognized hints to "auto".
func ResponsesImageDetail(detail string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(detail)); normalized {
	case "low", "high", "auto", "original":
		return normalized
	default:
		return DefaultResponsesImageDetail
	}
}

// ParseBase64DataURL returns the lowercased MIME type and base64 payload of a
// data URL. It reports false when the URL is not base64-encoded or names no
// MIME type.
func ParseBase64DataURL(dataURL string) (string, string, bool) {
	header, payload, ok := strings.Cut(strings.TrimSpace(dataURL), ",")
	if !ok {
		return "", "", false
	}
	scheme, metadata, ok := strings.Cut(header, ":")
	if !ok || !strings.EqualFold(scheme, "data") {
		return "", "", false
	}
	mediaType, params, _ := strings.Cut(metadata, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	base64Encoded := false
	for param := range strings.SplitSeq(params, ";") {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			base64Encoded = true
			break
		}
	}
	if mediaType == "" || !base64Encoded {
		return "", "", false
	}
	return mediaType, payload, true
}

// IsAudioMimeType reports whether mimeType names audio.
func IsAudioMimeType(mimeType string) bool {
	mediaType, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mimeType)), ";")
	return strings.HasPrefix(strings.TrimSpace(mediaType), "audio/")
}

// AudioMimeTypeFromFormat returns the MIME type for a Chat Completions
// input_audio format.
func AudioMimeTypeFromFormat(format string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(format)); normalized {
	case "":
		return ""
	case "mp3", "mpeg":
		return "audio/mpeg"
	case "wav", "wave":
		return "audio/wav"
	case "m4a", "m4b", "mp4":
		return "audio/mp4"
	default:
		if strings.Contains(normalized, "/") {
			return normalized
		}
		return "audio/" + normalized
	}
}

// AudioMimeTypeFromFilename infers an audio MIME type from a file extension.
func AudioMimeTypeFromFilename(filename string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".weba":
		return "audio/webm"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".opus":
		return "audio/opus"
	default:
		return ""
	}
}

// ChatAudioFormat returns the Chat Completions input_audio format for an audio
// MIME type.
func ChatAudioFormat(mimeType string) (string, bool) {
	mediaType, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mimeType)), ";")
	switch strings.TrimSpace(mediaType) {
	case "audio/mpeg", "audio/mp3":
		return "mp3", true
	case "audio/wav", "audio/wave", "audio/x-wav":
		return "wav", true
	default:
		return "", false
	}
}

// IsTextMimeType reports whether a MIME type is plain text that a target can
// carry as text: text/* and application/json, ignoring parameters.
func IsTextMimeType(mimeType string) bool {
	mediaType, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mimeType)), ";")
	mediaType = strings.TrimSpace(mediaType)
	return strings.HasPrefix(mediaType, "text/") || mediaType == "application/json"
}

// DecodeText decodes base64 file data as text. It reports false when the data
// is not valid base64 or the bytes are not UTF-8.
func DecodeText(base64Data string) (string, bool) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64Data))
	if err != nil || !utf8.Valid(decoded) {
		return "", false
	}
	return string(decoded), true
}
