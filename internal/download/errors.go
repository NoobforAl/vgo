// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package download

import (
	"fmt"
	"net/http"

	"github.com/NoobforAl/vgo/internal/apperr"
)

// Codes of the errors this package raises.
const (
	CodeDownload     apperr.Code = "downloader_error"
	CodeChecksum     apperr.Code = "downloader_checksum_error"
	CodeInterrupted  apperr.Code = "downloader_interrupted"
	CodeChecksumType apperr.Code = "box_checksum_invalid_type"
	CodeBadRequest   apperr.Code = "download_invalid_request"
	CodeTooLarge     apperr.Code = "download_too_large"
	CodeStorage      apperr.Code = "download_storage_failed"
	CodeInUse        apperr.Code = "download_in_use"
	CodeNotFound     apperr.Code = "download_not_found"
	CodeNotResumable apperr.Code = "download_not_resumable"
)

// Errors to compare with errors.Is.
var (
	// ErrDownload is a request that failed. Its cause is a *StatusError when the
	// server answered with an error status.
	ErrDownload = apperr.New(CodeDownload,
		"An error occurred while downloading the remote file. The error\n"+
			"message, if any, is reproduced below. Please fix this error and try\n"+
			"again.\n\n%{url}").
		WithClass("Vagrant::Errors::DownloaderError")

	ErrChecksum = apperr.New(CodeChecksum,
		"The calculated checksum of the requested file does not match the expected\n"+
			"checksum!\n\n"+
			"File source:         %{source}\n"+
			"Checksum type:       %{type}\n"+
			"Expected checksum:   %{expected_checksum}\n"+
			"Calculated checksum: %{actual_checksum}").
		WithClass("Vagrant::Errors::DownloaderChecksumError")

	// ErrInterrupted is a cancelled download. The partial file is kept.
	ErrInterrupted = apperr.New(CodeInterrupted,
		"The download was interrupted by an external signal. It did not\ncomplete.").
		WithClass("Vagrant::Errors::DownloaderInterrupted")

	ErrChecksumType = apperr.New(CodeChecksumType,
		"The specified checksum type is not supported by vgo: %{type}.\n"+
			"vgo supports the following checksum types:\n\nmd5, sha1, sha256, sha384, sha512").
		WithClass("Vagrant::Errors::BoxChecksumInvalidType")

	ErrBadRequest = apperr.New(CodeBadRequest, "vgo cannot download %{url}: %{reason}.")

	ErrTooLarge = apperr.New(CodeTooLarge,
		"The document at %{url} is larger than the %{limit} bytes allowed.")

	ErrStorage = apperr.New(CodeStorage, "vgo cannot use the download directory.\n\nPath: %{path}")

	// ErrInUse means that another task holds the file.
	ErrInUse = apperr.New(CodeInUse, "Another process or task is using the download %{id}.")

	ErrNotFound = apperr.New(CodeNotFound, "There is no unfinished download%{which}.")

	ErrNotResumable = apperr.New(CodeNotResumable,
		"The download %{id} cannot be resumed from here because %{reason}.\n"+
			"Run the command that started it again, with the same URL.")
)

// StatusError is an HTTP answer that is not a success.
type StatusError struct {
	StatusCode int
}

// Error describes the status.
func (e *StatusError) Error() string {
	return fmt.Sprintf("the server answered %d %s", e.StatusCode, http.StatusText(e.StatusCode))
}
