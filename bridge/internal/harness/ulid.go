package harness

import (
	"crypto/rand"
	"encoding/binary"
	"time"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func newULID(now time.Time) string {
	var raw [16]byte
	ms := uint64(now.UTC().UnixMilli())
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	if _, err := rand.Read(raw[6:]); err != nil {
		binary.BigEndian.PutUint64(raw[8:], uint64(now.UnixNano()))
	}
	var out [26]byte
	out[0] = crockford[(raw[0]>>5)&0x07]
	out[1] = crockford[raw[0]&0x1f]
	out[2] = crockford[(raw[1]>>3)&0x1f]
	out[3] = crockford[((raw[1]&0x07)<<2)|((raw[2]>>6)&0x03)]
	out[4] = crockford[(raw[2]>>1)&0x1f]
	out[5] = crockford[((raw[2]&0x01)<<4)|((raw[3]>>4)&0x0f)]
	out[6] = crockford[((raw[3]&0x0f)<<1)|((raw[4]>>7)&0x01)]
	out[7] = crockford[(raw[4]>>2)&0x1f]
	out[8] = crockford[((raw[4]&0x03)<<3)|((raw[5]>>5)&0x07)]
	out[9] = crockford[raw[5]&0x1f]
	// remaining 80 bits (raw[6:16]) encoded in 16 chars
	var tail [10]byte
	copy(tail[:], raw[6:])
	out[10] = crockford[(tail[0]>>3)&0x1f]
	out[11] = crockford[((tail[0]&0x07)<<2)|((tail[1]>>6)&0x03)]
	out[12] = crockford[(tail[1]>>1)&0x1f]
	out[13] = crockford[((tail[1]&0x01)<<4)|((tail[2]>>4)&0x0f)]
	out[14] = crockford[((tail[2]&0x0f)<<1)|((tail[3]>>7)&0x01)]
	out[15] = crockford[(tail[3]>>2)&0x1f]
	out[16] = crockford[((tail[3]&0x03)<<3)|((tail[4]>>5)&0x07)]
	out[17] = crockford[tail[4]&0x1f]
	out[18] = crockford[(tail[5]>>3)&0x1f]
	out[19] = crockford[((tail[5]&0x07)<<2)|((tail[6]>>6)&0x03)]
	out[20] = crockford[(tail[6]>>1)&0x1f]
	out[21] = crockford[((tail[6]&0x01)<<4)|((tail[7]>>4)&0x0f)]
	out[22] = crockford[((tail[7]&0x0f)<<1)|((tail[8]>>7)&0x01)]
	out[23] = crockford[(tail[8]>>2)&0x1f]
	out[24] = crockford[((tail[8]&0x03)<<3)|((tail[9]>>5)&0x07)]
	out[25] = crockford[tail[9]&0x1f]
	return string(out[:])
}

func validULIDID(id string) bool {
	if len(id) != 29 || id[0] != 'a' || id[1] != 'v' || id[2] != '-' {
		return false
	}
	if id[3] < '0' || id[3] > '7' {
		return false
	}
	for i := 4; i < len(id); i++ {
		switch {
		case id[i] >= '0' && id[i] <= '9':
		case id[i] >= 'A' && id[i] <= 'H':
		case id[i] >= 'J' && id[i] <= 'K':
		case id[i] >= 'M' && id[i] <= 'N':
		case id[i] >= 'P' && id[i] <= 'T':
		case id[i] >= 'V' && id[i] <= 'Z':
		default:
			return false
		}
	}
	return true
}
