package hgsign

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// SignProfile configures per-request Hongguo signing fields with no global
// mutable state. The zero value carries clean all-zero device flags and
// defaults a nil Status to medusaDeviceStatus (369).
type SignProfile struct {
	Flags       [8]byte                   // x-medusa field 10 & x-gorgon bytes 4-5; zero value is clean all-zero device flags
	Status      *int64                    // nil defaults to medusaDeviceStatus (369); non-nil sets exact status including 0
	Emulator    bool                      // true skips real-device layout (for diagnostic ablation only)
	InstallMs   int64                     // optional override for MedusaDevice.InstallMillis (0 keeps deterministic hash)
	EnvOverride func(MedusaEnv) MedusaEnv // optional diagnostic/test transform applied to MedusaEnv
}

func DefaultPlaybackProfile() SignProfile {
	return SignProfile{}
}

func profileMedusaEnv(query, deviceID string, prof SignProfile) MedusaEnv {
	env := processMedusaEnv()
	if prof.Emulator {
		env.Device = nil
	} else {
		env.Device = medusaDeviceOf(query, deviceID)
		if env.Device != nil && prof.InstallMs != 0 {
			env.Device.InstallMillis = prof.InstallMs
		}
	}
	if prof.Status != nil {
		env.Status = *prof.Status
	} else {
		env.Status = medusaDeviceStatus
	}
	if prof.EnvOverride != nil {
		env = prof.EnvOverride(env)
	}
	return env
}

// SignPlaybackV5 signs a Hongguo V5 playback POST (body != nil) or video_tab
// GET (body == nil). It fills _rticket in place when present in pairs (or
// appends it), does not append ts, and steps _rticket offset 0..1023 until a
// supported x-medusa field-13 variant is selected.
func SignPlaybackV5(pairs [][2]string, nowMillis int64, body []byte, prof SignProfile, entropy *Entropy) (query string, headers map[string]string, err error) {
	ts := uint32(nowMillis / 1000)
	var bodyMD5 [16]byte
	if body != nil {
		bodyMD5 = md5Raw(body)
	}
	withTicket := append([][2]string(nil), pairs...)
	slot := -1
	for i, kv := range withTicket {
		if kv[0] == "_rticket" {
			slot = i
			break
		}
	}
	if slot < 0 {
		withTicket = append(withTicket, [2]string{"_rticket", ""})
		slot = len(withTicket) - 1
	}
	for offset := int64(0); offset < 1024; offset++ {
		withTicket[slot][1] = strconv.FormatInt(nowMillis+offset, 10)
		query = encodeQuery(withTicket)
		medusaIn, ok := newMedusaV5Input(query, body, ts)
		if !ok {
			continue
		}
		var ent Entropy
		if entropy == nil {
			ent = drawEntropy(nowMillis)
		} else {
			ent = *entropy
		}
		deviceID := queryValue(query, "device_id")
		env := profileMedusaEnv(query, deviceID, prof)
		flags := prof.Flags[:]
		headers = map[string]string{
			"x-khronos": strconv.FormatUint(uint64(ts), 10),
			"x-helios":  heliosV5(ts, ent.HeliosRandom),
			"x-medusa":  assembleMedusaV5WithFlags(medusaIn, deviceID, env, ent.medusaRandom(), flags),
		}
		if body != nil {
			headers["Content-Type"] = "application/json; charset=utf-8"
			headers["x-ss-stub"] = strings.ToUpper(hex.EncodeToString(bodyMD5[:]))
		}
		return query, headers, nil
	}
	return "", nil, fmt.Errorf("playback V5 signing branch unavailable")
}
