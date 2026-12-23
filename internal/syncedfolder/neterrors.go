// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import "github.com/NoobforAl/vgo/internal/apperr"

// The errors of the folders over the network. Compare them with errors.Is.
var (
	ErrFromBox = apperr.New("synced_folder_type_from_box",
		"The box asks for the synced folder %{folder} to be shared with the type \"%{type}\", which would\n"+
			"open this directory outside the project to the network of the machine:\n\n%{path}\n\n"+
			"A box may not do that. Name a type for the folder in your own Vagrantfile, or\n"+
			"turn it off with disabled: true.")

	ErrNFSNotSupported = newError("nfs_not_supported", "NFSNotSupported",
		"NFS synced folders cannot be used: %{reason}")
	ErrNFSAddress = newError("nfs_bad_address", "NFSNoHostIP",
		"NFS synced folders need an address of this computer and one of the machine in one\n"+
			"network, and vgo has none it can use: %{reason}")
	ErrNFSDupePerms = newError("nfs_dupe_permissions", "NFSDupePerms",
		"You have attempted to export the same NFS host path at %{hostpath} with\n"+
			"different options, or a directory inside it. Please set the same options.")
	ErrBadExports = newError("nfs_bad_exports", "NFSBadExports",
		"The exports file of this computer is not valid, and it was not vgo that made it so.\n"+
			"Correct /etc/exports and try again. The checker said:\n\n%{output}")
	ErrExportsDamaged = apperr.New("nfs_exports_damaged",
		"vgo changes nothing in /etc/exports, because a block it wrote there has no end any more.\n"+
			"Remove the block that starts with this line by hand:\n\n%{line}")
	ErrExports = newError("nfs_exports_failed", "NFSExportsFailed",
		"vgo could not change what this computer exports over NFS. /etc/exports is as it was\n"+
			"before, unless the message says otherwise. The command was:\n\n%{command}\n\nIt said:\n\n%{output}")
	ErrNFSServer = apperr.New("nfs_server_not_running",
		"The NFS server of this computer does not run. Start it and try again.\n"+
			"The command vgo used to start it: %{command}\n%{output}")

	ErrSMBNotSupported = newError("smb_not_supported", "SMBNotSupported",
		"SMB synced folders cannot be used: %{reason}")
	ErrSMBAdmin = apperr.New("smb_needs_administrator",
		"Windows lets only an administrator %{what} the shares of SMB synced folders. Run vgo from\n"+
			"a terminal opened with \"Run as administrator\", or use another type of folder.")
	ErrSMBCredentials = newError("smb_credentials_missing", "CredentialsRequestError",
		"SMB synced folders need the name and password of an account of this computer. vgo has no\n"+
			"terminal to ask on, so set smb_username and smb_password for the folder.")
	ErrSMBWrongCredentials = newError("smb_credentials_wrong", "CredentialsRequestError",
		"This computer accepted none of the names and passwords given for the SMB synced folders.")
	ErrSMBName = newError("smb_name_exists", "SMBNameError",
		"This computer already has an SMB share named %{name}, for another directory:\n\n"+
			"%{existing}\n\nvgo was going to share:\n\n%{path}\n\nSet another smb_id for the folder.")
	ErrSMBShare = newError("smb_share_failed", "DefineShareFailed",
		"vgo could not %{what} the SMB shares of this computer:\n\n%{output}")
	ErrSMBNoHost = newError("smb_no_host_address", "NoHostIPAddr",
		"The machine reaches none of the addresses of this computer (%{addresses}), so it cannot\n"+
			"mount SMB synced folders. Set smb_host to an address it reaches, or look at the\n"+
			"firewall of this computer.")
)
