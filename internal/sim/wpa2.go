package sim

import (
	"bytes"
	"crypto/aes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"sync"
)

// Pure-Go WPA2-PSK 4-way EAPOL handshake matching Lioslab's packages/sdk/src/wpa.ts & crates/lio-core/src/air.rs.

var (
	wpaRSNIE = []byte{48, 20, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 4, 1, 0, 0, 0x0f, 0xac, 2, 0, 0}

	wpaBSSID     = [6]byte{0x02, 0x4c, 0x49, 0x4f, 0x00, 0x11}
	wpaClientMAC = [6]byte{0x02, 0x4c, 0x49, 0x4f, 0x00, 0x03}

	pmkCacheMu sync.Mutex
	pmkCache   = make(map[string][]byte)
)

const (
	wpaKeyVersion   = 2 // HMAC-SHA1 + AES key wrap
	wpaKeyPairwise  = 0x0008
	wpaKeyInstall   = 0x0040
	wpaKeyAck       = 0x0080
	wpaKeyMIC       = 0x0100
	wpaKeySecure    = 0x0200
	wpaKeyEncrypted = 0x1000
)

func wpaHMACSHA1(key, msg []byte) []byte {
	mac := hmac.New(sha1.New, key)
	mac.Write(msg)
	return mac.Sum(nil)
}

// WPAMasterKey computes the 32-byte WPA2-PSK PMK via PBKDF2-HMAC-SHA1 (4096 rounds) or decodes a 64-hex-char raw PSK.
func WPAMasterKey(password string, ssid []byte) []byte {
	cacheKey := password + "\x00" + string(ssid)
	pmkCacheMu.Lock()
	if cached, ok := pmkCache[cacheKey]; ok {
		pmkCacheMu.Unlock()
		return cached
	}
	pmkCacheMu.Unlock()

	var out []byte
	if len(password) == 64 {
		if raw, err := hex.DecodeString(password); err == nil && len(raw) == 32 {
			out = raw
		}
	}
	if out == nil {
		p := []byte(password)
		buf := make([]byte, 40)
		for block := byte(1); block <= 2; block++ {
			in := make([]byte, len(ssid)+4)
			copy(in, ssid)
			in[len(ssid)+3] = block
			u := wpaHMACSHA1(p, in)
			t := make([]byte, 20)
			copy(t, u)
			for i := 1; i < 4096; i++ {
				u = wpaHMACSHA1(p, u)
				for k := 0; k < 20; k++ {
					t[k] ^= u[k]
				}
			}
			copy(buf[(int(block)-1)*20:], t)
		}
		out = buf[:32]
	}

	pmkCacheMu.Lock()
	pmkCache[cacheKey] = out
	pmkCacheMu.Unlock()
	return out
}

// wpaWrapKey implements RFC 3394 AES-128 Key Wrap.
func wpaWrapKey(kek, plain []byte) []byte {
	blk, err := aes.NewCipher(kek)
	if err != nil {
		return nil
	}
	n := len(plain) / 8
	a := []byte{0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6}
	r := make([]byte, len(plain))
	copy(r, plain)
	var in, out [16]byte
	for j := 0; j < 6; j++ {
		for i := 0; i < n; i++ {
			copy(in[0:8], a)
			copy(in[8:16], r[i*8:(i+1)*8])
			blk.Encrypt(out[:], in[:])
			copy(a, out[0:8])
			t := n*j + i + 1
			a[7] ^= byte(t)
			a[6] ^= byte(t >> 8)
			copy(r[i*8:(i+1)*8], out[8:16])
		}
	}
	res := make([]byte, 8+len(r))
	copy(res[0:8], a)
	copy(res[8:], r)
	return res
}

type eapolKey struct {
	info   uint16
	replay [8]byte
	nonce  [32]byte
	data   []byte
}

func buildEAPOLKey(k eapolKey, keyLen uint16, kck []byte) []byte {
	f := make([]byte, 99+len(k.data))
	f[0] = 2 // 802.1X-2004
	f[1] = 3 // EAPOL-Key
	binary.BigEndian.PutUint16(f[2:4], uint16(95+len(k.data)))
	f[4] = 2 // RSN Key Descriptor
	binary.BigEndian.PutUint16(f[5:7], k.info)
	binary.BigEndian.PutUint16(f[7:9], keyLen)
	copy(f[9:17], k.replay[:])
	copy(f[17:49], k.nonce[:])
	binary.BigEndian.PutUint16(f[97:99], uint16(len(k.data)))
	copy(f[99:], k.data)
	if len(kck) > 0 {
		mic := wpaHMACSHA1(kck, f)
		copy(f[81:97], mic[:16])
	}
	return f
}

func parseEAPOLKey(f []byte) (eapolKey, bool) {
	if len(f) < 99 || f[1] != 3 || f[4] != 2 {
		return eapolKey{}, false
	}
	dlen := int(binary.BigEndian.Uint16(f[97:99]))
	if len(f) < 99+dlen {
		return eapolKey{}, false
	}
	var k eapolKey
	k.info = binary.BigEndian.Uint16(f[5:7])
	copy(k.replay[:], f[9:17])
	copy(k.nonce[:], f[17:49])
	k.data = append([]byte(nil), f[99:99+dlen]...)
	return k, true
}

func verifyEAPOLMIC(f, kck []byte) bool {
	if len(f) < 99 {
		return false
	}
	end := 99 + int(binary.BigEndian.Uint16(f[97:99]))
	if end > len(f) {
		return false
	}
	cp := make([]byte, end)
	copy(cp, f[:end])
	clear(cp[81:97])
	mic := wpaHMACSHA1(kck, cp)
	return bytes.Equal(mic[:16], f[81:97])
}

func wpaPairKeys(pmk []byte, ap, sta [6]byte, apNonce, staNonce [32]byte) (kck, kek []byte) {
	m1, m2 := ap[:], sta[:]
	if bytes.Compare(m2, m1) < 0 {
		m1, m2 = m2, m1
	}
	n1, n2 := apNonce[:], staNonce[:]
	if bytes.Compare(n2, n1) < 0 {
		n1, n2 = n2, n1
	}
	seed := make([]byte, 0, 23+12+64+1)
	seed = append(seed, []byte("Pairwise key expansion")...)
	seed = append(seed, 0)
	seed = append(seed, m1...)
	seed = append(seed, m2...)
	seed = append(seed, n1...)
	seed = append(seed, n2...)

	s0 := append(append([]byte(nil), seed...), 0)
	s1 := append(append([]byte(nil), seed...), 1)
	all := append(wpaHMACSHA1(pmk, s0), wpaHMACSHA1(pmk, s1)...)
	return all[:16], all[16:32]
}

// WPAAuthenticator runs the virtual AP side of a WPA2-PSK 4-way handshake when a board joins as STA.
type WPAAuthenticator struct {
	pmk     []byte
	ap      [6]byte
	sta     [6]byte
	nonce   [32]byte
	group   [16]byte
	counter byte
	kck     []byte
	kek     []byte
	stage   int // 0=waiting M2, 1=waiting M4, 2=done
}

func newWPAAuthenticator(password string, ssid []byte, ap, sta [6]byte) *WPAAuthenticator {
	a := &WPAAuthenticator{
		pmk: WPAMasterKey(password, ssid),
		ap:  ap,
		sta: sta,
	}
	_, _ = rand.Read(a.nonce[:])
	_, _ = rand.Read(a.group[:])
	return a
}

// BuildMessage1 constructs EAPOL M1 (ANonce) to initiate the 4-way handshake.
func (a *WPAAuthenticator) BuildMessage1() []byte {
	a.counter++
	var rep [8]byte
	rep[7] = a.counter
	return buildEAPOLKey(eapolKey{
		info:   wpaKeyVersion | wpaKeyPairwise | wpaKeyAck,
		replay: rep,
		nonce:  a.nonce,
	}, 16, nil)
}

// Receive processes M2 or M4 from the board STA, returning (replyEAPOL, handshakeDone, wrongPassword).
func (a *WPAAuthenticator) Receive(eapol []byte) (reply []byte, done bool, wrongPass bool) {
	k, ok := parseEAPOLKey(eapol)
	if !ok || (k.info&wpaKeyMIC) == 0 || (k.info&wpaKeyAck) != 0 {
		return nil, false, false
	}
	if a.stage == 0 {
		kck, kek := wpaPairKeys(a.pmk, a.ap, a.sta, a.nonce, k.nonce)
		if !verifyEAPOLMIC(eapol, kck) {
			return nil, false, true
		}
		a.kck, a.kek = kck, kek
		a.stage = 1
		a.counter++
		var rep [8]byte
		rep[7] = a.counter
		// Build M3 with RSN IE + GTK KDE wrapped via AES-128 Key Wrap
		kde := make([]byte, 0, len(wpaRSNIE)+8+len(a.group))
		kde = append(kde, wpaRSNIE...)
		kde = append(kde, 0xdd, 22, 0, 0x0f, 0xac, 1, 1, 0)
		kde = append(kde, a.group[:]...)
		paddedLen := ((len(kde) + 1 + 7) / 8) * 8
		padded := make([]byte, paddedLen)
		copy(padded, kde)
		padded[len(kde)] = 0xdd
		wrapped := wpaWrapKey(a.kek, padded)
		info := uint16(wpaKeyVersion | wpaKeyPairwise | wpaKeyInstall | wpaKeyAck | wpaKeyMIC | wpaKeySecure | wpaKeyEncrypted)
		return buildEAPOLKey(eapolKey{
			info:   info,
			replay: rep,
			nonce:  a.nonce,
			data:   wrapped,
		}, 16, a.kck), false, false
	}
	if a.stage == 1 && (k.info&wpaKeySecure) != 0 && verifyEAPOLMIC(eapol, a.kck) {
		a.stage = 2
		return nil, true, false
	}
	return nil, false, false
}

// WPASupplicant runs the virtual client side of a WPA2-PSK handshake when joining the board's SoftAP.
type WPASupplicant struct {
	pmk   []byte
	ap    [6]byte
	sta   [6]byte
	nonce [32]byte
	kck   []byte
	kek   []byte
	done  bool
}

func newWPASupplicant(password string, ssid []byte, ap, sta [6]byte) *WPASupplicant {
	s := &WPASupplicant{
		pmk: WPAMasterKey(password, ssid),
		ap:  ap,
		sta: sta,
	}
	_, _ = rand.Read(s.nonce[:])
	return s
}

// Receive processes M1 or M3 from the board SoftAP, returning (replyEAPOL, handshakeDone).
func (s *WPASupplicant) Receive(eapol []byte) (reply []byte, done bool) {
	k, ok := parseEAPOLKey(eapol)
	if !ok || (k.info&wpaKeyAck) == 0 {
		return nil, false
	}
	if (k.info & wpaKeyMIC) == 0 {
		// Message 1 -> reply with Message 2
		s.kck, s.kek = wpaPairKeys(s.pmk, s.ap, s.sta, k.nonce, s.nonce)
		return buildEAPOLKey(eapolKey{
			info:   wpaKeyVersion | wpaKeyPairwise | wpaKeyMIC,
			replay: k.replay,
			nonce:  s.nonce,
			data:   append([]byte(nil), wpaRSNIE...),
		}, 0, s.kck), false
	}
	if len(s.kck) == 0 || !verifyEAPOLMIC(eapol, s.kck) {
		return nil, false
	}
	// Message 3 -> reply with Message 4
	info := uint16(wpaKeyVersion | wpaKeyMIC | wpaKeySecure | (k.info & wpaKeyPairwise))
	s.done = true
	return buildEAPOLKey(eapolKey{
		info:   info,
		replay: k.replay,
	}, 0, s.kck), true
}
