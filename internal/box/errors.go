// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"github.com/NoobforAl/vgo/internal/apperr"
	"github.com/NoobforAl/vgo/internal/secrets"
)

func vagrantError(code apperr.Code, class, message string) *apperr.Error {
	return apperr.New(code, message).WithClass("Vagrant::Errors::" + class)
}

// Errors of adding a box. Compare with errors.Is.
var (
	ErrAddDirectVersion = vagrantError("box_add_direct_version", "BoxAddDirectVersion",
		"A version constraint was given with a box file. Version constraints only\n"+
			"work with boxes from a catalog. Remove the constraint and try again.")
	ErrAddMetadataMultiURL = vagrantError("box_add_metadata_multi_url", "BoxAddMetadataMultiURL",
		"Multiple URLs for a box cannot be specified when adding versioned boxes.\n"+
			"Specify a single URL to the box metadata (JSON). The URLs were:\n\n%{urls}")
	ErrAddNameMismatch = vagrantError("box_add_name_mismatch", "BoxAddNameMismatch",
		"The box you're adding has a name different from the name you requested.\n"+
			"For boxes with metadata, you cannot override the name.\n\n"+
			"Requested name: %{requested_name}\nActual name: %{actual_name}")
	ErrAddNameRequired = vagrantError("box_add_name_required", "BoxAddNameRequired",
		"A name is required when adding a box file directly. Pass the `--name`\n"+
			"parameter to `vgo box add`.")
	ErrAddNoMatchingProvider = vagrantError("box_add_no_matching_provider", "BoxAddNoMatchingProvider",
		"The box you're attempting to add doesn't support the provider you\n"+
			"requested.\n\nName: %{name}\nAddress: %{url}\nRequested provider: %{requested}")
	ErrAddNoArchitectureSupport = vagrantError("box_add_no_architecture_support", "BoxAddNoArchitectureSupport",
		"The box you're attempting to add doesn't support the requested\n"+
			"architecture.\n\nBox: %{name}\nAddress: %{url}\nArchitecture: %{architecture}")
	ErrAddNoMatchingArchitecture = vagrantError("box_add_no_matching_architecture", "BoxAddNoMatchingArchitecture",
		"The box '%{name}' doesn't support the architecture %{architecture} with the\n"+
			"provider %{provider}. These providers support that architecture:\n\n"+
			"  %{supported_providers}\n\nAddress: %{url}")
	ErrAddNoMatchingProviderVersion = vagrantError("box_add_no_matching_provider_version", "BoxAddNoMatchingProviderVersion",
		"The box you're attempting to add has no available version that matches\n"+
			"the constraints you requested with support for the required provider and\n"+
			"architecture.\n\nBox: %{name}\nAddress: %{url}\nConstraints: %{constraints}\n"+
			"Provider: %{provider}\nArchitecture: %{architecture}\nVersions with that support: %{versions}")
	ErrAddNoMatchingVersion = vagrantError("box_add_no_matching_version", "BoxAddNoMatchingVersion",
		"The box you're attempting to add has no available version that matches\n"+
			"the constraints you requested.\n\nBox: %{name}\nAddress: %{url}\n"+
			"Constraints: %{constraints}\nAvailable versions: %{versions}")
	ErrAddShortNotFound = vagrantError("box_add_short_not_found", "BoxAddShortNotFound",
		"The box '%{name}' could not be found or could not be accessed in the\n"+
			"remote catalog.\n\nURL: %{url}\nError: %{error}")
	ErrAlreadyExists = vagrantError("box_add_exists", "BoxAlreadyExists",
		"The box you're attempting to add already exists. Remove it before adding\n"+
			"it again or add it with the `--force` flag.\n\n"+
			"Name: %{name}\nProvider: %{provider}\nVersion: %{version}")
	ErrProviderDoesntMatch = vagrantError("box_provider_doesnt_match", "BoxProviderDoesntMatch",
		"The box you attempted to add doesn't match the provider you specified.\n\n"+
			"Provider expected: %{expected}\nProvider of box: %{actual}")
	ErrProviderRequired = apperr.New("box_provider_required",
		"The box '%{name}' supports several providers: %{providers}.\n"+
			"Choose one with `--provider`.")
	ErrServerNotSet = vagrantError("box_server_not_set", "BoxServerNotSet",
		"No catalog server is set, so '%{name}' cannot be added by its short name.\n"+
			"vgo has no default server. Set the VAGRANT_SERVER_URL environment\n"+
			"variable, or `config.vm.box_server_url` in the Vagrantfile.\n"+
			"If you meant a path to a box file, check that the file exists.")
	ErrServerURL = apperr.New("box_server_url_invalid",
		"The catalog server URL '%{url}', from %{source}, is not an http or https URL.")
	ErrFileNotExist = vagrantError("box_file_not_exist", "BoxFileNotExist",
		"The box file '%{path}' does not exist or is not a file.")
	ErrUnsupportedSource = apperr.New("box_source_unsupported",
		"A box cannot be read from '%{url}': %{reason}.")
	ErrInvalidOptions = apperr.New(apperr.CodeInvalidOptions, "%{reason}").
				WithClass("Vagrant::Errors::CLIInvalidOptions")
	ErrDiskSpace = apperr.New("box_disk_space",
		"Not enough free disk space to %{action}.\n\n"+
			"Needed: at least %{need}\nFree: %{free}\nDirectory: %{path}")
)

// Errors of box files and catalog metadata.
var (
	ErrChecksumInvalidType = vagrantError("box_checksum_invalid_type", "BoxChecksumInvalidType",
		"The specified checksum type is not supported: '%{type}'.\n"+
			"Supported types: md5, sha1, sha256, sha384, sha512.")
	ErrChecksumInvalid = apperr.New("box_checksum_invalid",
		"'%{value}' is not a %{type} checksum: it must be %{length} hexadecimal characters.")
	ErrChecksumMismatch = vagrantError("box_checksum_mismatch", "BoxChecksumMismatch",
		"The checksum of the file did not match the expected value.\n\n"+
			"Expected: %{expected}\nReceived: %{actual}")
	ErrUnpackage = vagrantError("box_unpackage_failure", "BoxUnpackageFailure",
		"The box could not be unpacked: %{reason}")
	ErrUnsafeArchive = vagrantError("box_unsafe_archive", "BoxUnpackageFailure",
		"The box was refused because it is not safe to unpack.\n\n"+
			"Entry: %{entry}\nReason: %{reason}")
	ErrMetadataFileNotFound = vagrantError("box_metadata_file_not_found", "BoxMetadataFileNotFound",
		"The \"metadata.json\" file for the box '%{name}' was not found. Boxes\n"+
			"require this file to say which provider they were made for.")
	ErrMetadataCorrupted = vagrantError("box_metadata_corrupted", "BoxMetadataCorrupted",
		"The metadata associated with the box '%{name}' appears corrupted. Remove\n"+
			"the box, add it again, and try again.")
	ErrMetadataMissingFields = vagrantError("box_metadata_missing_required_fields", "BoxMetadataMissingRequiredFields",
		"The metadata associated with the box '%{name}' is missing the required\n"+
			"field 'provider'.")
	ErrMetadataMalformed = vagrantError("box_metadata_malformed", "BoxMetadataMalformed",
		"The metadata for the box was malformed:\n\n%{error}")
	ErrMetadataMalformedVersion = vagrantError("box_metadata_malformed_version", "BoxMetadataMalformedVersion",
		"A version of the box in the catalog cannot be parsed: '%{version}'.")
	ErrMetadataDownload = vagrantError("box_metadata_download_error", "BoxMetadataDownloadError",
		"There was an error while downloading the metadata for this box:\n\n%{message}")
)

// Errors of installed boxes.
var (
	ErrInvalidName = apperr.New("box_invalid_name",
		"'%{name}' cannot be used as a box %{what}.")
	ErrNotFound = vagrantError("box_not_found", "BoxNotFound",
		"The box '%{name}' does not exist. The installed boxes are shown by\n"+
			"`vgo box list`.")
	ErrNotFoundWithProviderAndVersion = vagrantError("box_not_found_with_provider_and_version",
		"BoxNotFoundWithProviderAndVersion",
		"The box '%{name}' (v%{version}) with provider '%{provider}' could not be\n"+
			"found. The installed boxes are shown by `vgo box list`.")
	ErrVersionInvalid = vagrantError("box_version_invalid", "BoxVersionInvalid",
		"The format of the box version constraint (%{version}) is incorrect.\n"+
			"Examples of valid values: 2.0, 2.1.4, >= 2, < 3.0.0")
	ErrRemoveNotFound = vagrantError("box_remove_not_found", "BoxRemoveNotFound",
		"The box you requested to be removed could not be found. No boxes named\n"+
			"'%{name}' could be found.")
	ErrRemoveVersionNotFound = vagrantError("box_remove_version_not_found", "BoxRemoveVersionNotFound",
		"Version '%{version}' of the box '%{name}' is not installed. The available\n"+
			"versions are:\n\n%{versions}")
	ErrRemoveProviderNotFound = vagrantError("box_remove_provider_not_found", "BoxRemoveProviderNotFound",
		"The box '%{name}' version '%{version}' exists but not with the provider\n"+
			"'%{provider}'. The providers for this are: %{providers}")
	ErrRemoveArchitectureNotFound = vagrantError("box_remove_architecture_not_found", "BoxRemoveArchitectureNotFound",
		"The box '%{name}' version '%{version}' with provider '%{provider}' is not\n"+
			"installed for the architecture '%{architecture}'. The available\n"+
			"architectures are: %{architectures}")
	ErrRemoveMultiVersion = vagrantError("box_remove_multi_version", "BoxRemoveMultiVersion",
		"The box '%{name}' has multiple versions. Specify which one to remove with\n"+
			"the `--box-version` flag, or `--all` to remove all of them. The available\n"+
			"versions are:\n\n%{versions}")
	ErrRemoveMultiProvider = vagrantError("box_remove_multi_provider", "BoxRemoveMultiProvider",
		"The box '%{name}' version '%{version}' has multiple providers. Select one\n"+
			"with `--provider`, or specify `--all-providers`.\n\n"+
			"Available providers: %{providers}")
	ErrRemoveMultiArchitecture = vagrantError("box_remove_multi_architecture", "BoxRemoveMultiArchitecture",
		"The box '%{name}' version '%{version}' with provider '%{provider}' has\n"+
			"multiple architectures. Select one with `--architecture`, or specify\n"+
			"`--all-architectures`. The available architectures are: %{architectures}")
	ErrUpdateNoMetadata = vagrantError("box_update_no_metadata", "BoxUpdateNoMetadata",
		"The box '%{name}' is not a versioned box: it was added directly instead of\n"+
			"from a catalog, so there is no version information to check.")
)

// scrub removes URL credentials from text shown to the user.
func scrub(text string) string { return (*secrets.Scrubber)(nil).Scrub(text) }

// scrubbedError keeps the cause but shows it without URL credentials.
type scrubbedError struct{ err error }

func (e scrubbedError) Error() string { return scrub(e.err.Error()) }

func (e scrubbedError) Unwrap() error { return e.err }
