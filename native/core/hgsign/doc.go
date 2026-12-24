// Package hgsign signs Hongguo (com.phoenix.read) app API requests with the
// x-gorgon, x-helios, x-medusa v5, x-argus (551), and x-ladon headers.
//
// Core primitives are copied from github.com/margbug01/openhongguo
// internal/protocol/sign at v0.4.2-0.20261202073047-cb2a78aaa519 (aes, const,
// f13, f13_v5, gorgon, helios, medusa, medusa_device, medusa_v5, playback,
// playback_v5, prim, proto, request, sm3, and the playback v5 constants and
// AES), because that package is internal to the module and account/playback
// requests need it directly. SignProfile configures per-call signing fields
// without global mutable state.
package hgsign
