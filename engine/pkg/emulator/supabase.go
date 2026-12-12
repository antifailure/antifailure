package emulator

import "github.com/antifailure/antifailure/engine/pkg/extension"

// Supabase Storage, and why it is the one emulator here that Antifailure
// writes itself.
//
// emulate.go and the package comment above say that Antifailure writes no
// emulators. This is the stated exception. The vendor's own image,
// supabase/storage-api, could not be wired as a container in an environment
// whose database is a docker container: it needs a Postgres with the Supabase
// roles, a JWT secret shared with the application's keys, and a database
// address the registry cannot give it. So the Storage surface is answered
// inside the sidecar by a small in-memory store, in cmd/af-proxy/supabase_storage.go.
// It is registered here as first party, so the registry, the surface table and
// the notices read it from the same declaration as every other emulator.
//
// The registration is the surface and nothing else. Nothing here starts a
// container, and Image, Port, Env and Command are empty by validation.

// SupabaseStorageName is the value an egress rule names this emulator by.
const SupabaseStorageName = "supabase-storage"

func init() {
	register(supabaseStorage)
}

var supabaseStorage = &Emulator{
	EmulatorName: SupabaseStorageName,
	Vendor:       "Supabase",
	Project:      "Supabase Storage (emulated by Antifailure)",
	ProjectURL:   "https://github.com/supabase/storage",
	// Antifailure builds it, so it is not the vendor's and not a community
	// project. Official is false because the vendor does not ship it.
	Official:   false,
	Maintainer: extension.MaintainerFirstParty,
	InSidecar:  true,
	// The emulator is this repository's own code, so it is under the
	// repository's licence, which is MIT outside ee/.
	Licence: Licence{
		Name:   "MIT License",
		Holder: "Copyright (c) 2026 Antifailure",
		URL:    "https://github.com/antifailure/antifailure/blob/main/LICENSE",
	},
	Services: []Service{
		{
			Name: "Supabase Storage",
			// One pattern covers the project host and the storage host, because
			// a leading star stands for one or more labels: *.supabase.co matches
			// abc.supabase.co and abc.storage.supabase.co alike.
			Hosts: []string{"*.supabase.co"},
			Proves: "createBucket, upload, download, list, createSignedUrl and remove, " +
				"through @supabase/supabase-js 2.120.0",
			Note: "Keys are not verified, because the application may present production's key. " +
				"The key is never stored, logged or sent anywhere, since this route is answered in the sidecar. " +
				"Production's key is kept from a real host by the egress policy (a Supabase branch's host scope, " +
				"or the default block on every other Supabase route), not by a check of its shape. A JWT's role is " +
				"read without checking its signature. A secret key (sb_secret_) reads a private " +
				"bucket, a publishable key (sb_publishable_) and any other caller read only " +
				"public buckets. Uploads, moves and deletes are accepted from any caller, " +
				"because row level security policies are not emulated. Limits: 64 MiB per object, 256 MiB in total, 1000 buckets and 100000 " +
				"objects, with the bucket's own size and MIME rules applied. State lives in " +
				"memory and is gone when the environment is.",
		},
	},
	Outside: []Service{
		{
			Name: "Supabase Postgres, Auth and REST",
			Note: "The database, /auth/v1 and /rest/v1 are not answered here. The egress rule " +
				"for Supabase names only /storage/v1, so those calls fall to the default rule " +
				"and are refused rather than given a plausible answer.",
		},
		{
			Name: "Resumable (TUS) uploads, image transformations, the S3 protocol, list-v2, " +
				"versioning, vector storage and Iceberg tables",
			Note: "Each is answered 501 with the message that it is not emulated, so an " +
				"application that uses one fails loudly rather than receiving a wrong answer.",
		},
	},
}
