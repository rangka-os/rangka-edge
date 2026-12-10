// Package update replaces the rangka-edge binary with a signed release (rangka-edge#9).
//
// A release is a manifest signed with Ed25519 by the release key, whose public half is built into the binary
// (-ldflags "-X github.com/rangka-os/rangka-edge/internal/update.releaseKeys=<base64>[,<base64>]"). The manifest
// names the version, a SHA-256 and size per platform, and who gets it (rollout: outlets and a percentage). The agent:
//
//  1. fetches the manifest and checks its signature against a built-in key (a build without a key never updates);
//  2. refuses a version that is not newer than the running one (no downgrade, so an old signed manifest replayed
//     does nothing) or one that failed here before;
//  3. downloads its platform's binary, refusing it unless size and SHA-256 match the signed manifest (a tampered
//     binary never runs);
//  4. runs `<new> version`, which must print the manifest's version;
//  5. swaps the files in the binary's directory: rangka-edge → rangka-edge.old, the new file → rangka-edge (renames,
//     so the binary is either the old one or the new one; a failed second rename puts the old one back), records
//     state "installed" and restarts;
//  6. the new binary counts its start; once serve or run has been up and healthy for a minute it commits (state
//     "committed", the old file removed). A start that fails, or a second start without a commit (a crash loop),
//     puts rangka-edge.old back, restarts it, and refuses that version from then on.
//
// On Windows a running .exe can be renamed but not overwritten, so the same renames work there; the old file is
// removed on the next start.
package update
