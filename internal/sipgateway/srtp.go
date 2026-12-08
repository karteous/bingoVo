package sipgateway

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

const (
	srtpSuiteAESCM128HMACSHA180 = "AES_CM_128_HMAC_SHA1_80"
	srtpSuiteAESCM128HMACSHA132 = "AES_CM_128_HMAC_SHA1_32"

	srtpMasterKeyLen  = 16
	srtpMasterSaltLen = 14
)

type sdpCrypto struct {
	Tag        int
	Suite      string
	MasterKey  []byte
	MasterSalt []byte
	RawInline  string
}

func (c sdpCrypto) AttributeLine() string {
	return fmt.Sprintf("a=crypto:%d %s inline:%s", c.Tag, c.Suite, c.RawInline)
}

func generateSDPCrypto(tag int, suite string) (sdpCrypto, error) {
	if !isSupportedSRTPSuite(suite) {
		return sdpCrypto{}, fmt.Errorf("unsupported SRTP suite %q", suite)
	}
	raw := make([]byte, srtpMasterKeyLen+srtpMasterSaltLen)
	if _, err := rand.Read(raw); err != nil {
		return sdpCrypto{}, err
	}
	return sdpCrypto{
		Tag:        tag,
		Suite:      suite,
		MasterKey:  append([]byte(nil), raw[:srtpMasterKeyLen]...),
		MasterSalt: append([]byte(nil), raw[srtpMasterKeyLen:]...),
		RawInline:  base64.StdEncoding.EncodeToString(raw),
	}, nil
}

func parseSDPCryptoLine(line string) (sdpCrypto, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 9 || !strings.EqualFold(trimmed[:9], "a=crypto:") {
		return sdpCrypto{}, false
	}
	fields := strings.Fields(trimmed[9:])
	if len(fields) < 3 {
		return sdpCrypto{}, false
	}
	tag, err := strconv.Atoi(fields[0])
	if err != nil || tag < 1 {
		return sdpCrypto{}, false
	}
	suite := strings.ToUpper(fields[1])
	if !isSupportedSRTPSuite(suite) {
		return sdpCrypto{}, false
	}
	var inlineB64 string
	for _, f := range fields[2:] {
		if strings.HasPrefix(strings.ToLower(f), "inline:") {
			inlineB64 = f[7:]
			if semi := strings.IndexByte(inlineB64, '|'); semi >= 0 {
				inlineB64 = inlineB64[:semi]
			}
			break
		}
	}
	if inlineB64 == "" {
		return sdpCrypto{}, false
	}
	raw, err := decodeBase64Flexible(inlineB64)
	if err != nil || len(raw) != srtpMasterKeyLen+srtpMasterSaltLen {
		return sdpCrypto{}, false
	}
	return sdpCrypto{
		Tag:        tag,
		Suite:      suite,
		MasterKey:  raw[:srtpMasterKeyLen],
		MasterSalt: raw[srtpMasterKeyLen:],
		RawInline:  base64.StdEncoding.EncodeToString(raw),
	}, true
}

func decodeBase64Flexible(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func isSupportedSRTPSuite(suite string) bool {
	switch strings.ToUpper(suite) {
	case srtpSuiteAESCM128HMACSHA180, srtpSuiteAESCM128HMACSHA132:
		return true
	default:
		return false
	}
}

type srtpContext struct {
	mu      sync.Mutex
	block   cipher.Block
	salt    []byte // 14 bytes
	authKey []byte // 20 bytes
	tagLen  int

	rocInited bool
	roc       uint32
	sl        uint16
}

func newSRTPContext(suite string, masterKey, masterSalt []byte) (*srtpContext, error) {
	if len(masterKey) != srtpMasterKeyLen || len(masterSalt) != srtpMasterSaltLen {
		return nil, errors.New("sipgateway: invalid SRTP master key/salt length")
	}
	tagLen := 0
	switch strings.ToUpper(suite) {
	case srtpSuiteAESCM128HMACSHA180:
		tagLen = 10
	case srtpSuiteAESCM128HMACSHA132:
		tagLen = 4
	default:
		return nil, fmt.Errorf("sipgateway: unsupported SRTP suite %q", suite)
	}

	masterBlock, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	encKey := srtpDeriveKey(masterBlock, masterSalt, 0x00, 16)
	authKey := srtpDeriveKey(masterBlock, masterSalt, 0x01, 20)
	sessSalt := srtpDeriveKey(masterBlock, masterSalt, 0x02, 14)

	sessBlock, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	return &srtpContext{
		block:   sessBlock,
		salt:    sessSalt,
		authKey: authKey,
		tagLen:  tagLen,
	}, nil
}

// srtpDeriveKey implements RFC 3711 section 4.3.1 AES-CM key derivation.
func srtpDeriveKey(block cipher.Block, masterSalt []byte, label byte, outLen int) []byte {
	iv := make([]byte, 16)
	copy(iv[:14], masterSalt)
	iv[7] ^= label

	out := make([]byte, 0, outLen)
	counter := uint16(0)
	buf := make([]byte, 16)
	for len(out) < outLen {
		binary.BigEndian.PutUint16(iv[14:16], counter)
		block.Encrypt(buf, iv)
		need := outLen - len(out)
		if need > 16 {
			need = 16
		}
		out = append(out, buf[:need]...)
		counter++
	}
	return out
}

func (c *srtpContext) buildPacketIV(ssrc uint32, roc uint32, seq uint16) []byte {
	iv := make([]byte, 16)
	copy(iv[:14], c.salt)
	var ssrcBuf [4]byte
	binary.BigEndian.PutUint32(ssrcBuf[:], ssrc)
	for i := 0; i < 4; i++ {
		iv[4+i] ^= ssrcBuf[i]
	}
	var idxBuf [6]byte
	binary.BigEndian.PutUint32(idxBuf[0:4], roc)
	binary.BigEndian.PutUint16(idxBuf[4:6], seq)
	for i := 0; i < 6; i++ {
		iv[8+i] ^= idxBuf[i]
	}
	return iv
}

func rtpHeaderLength(pkt []byte) (int, error) {
	if len(pkt) < 12 || pkt[0]>>6 != 2 {
		return 0, errors.New("sipgateway: invalid RTP packet")
	}
	headerLen := 12 + int(pkt[0]&0x0f)*4
	if len(pkt) < headerLen {
		return 0, errors.New("sipgateway: truncated RTP CSRC header")
	}
	if pkt[0]&0x10 != 0 {
		if len(pkt) < headerLen+4 {
			return 0, errors.New("sipgateway: truncated RTP extension header")
		}
		extWords := int(binary.BigEndian.Uint16(pkt[headerLen+2 : headerLen+4]))
		headerLen += 4 + extWords*4
		if len(pkt) < headerLen {
			return 0, errors.New("sipgateway: truncated RTP extension payload")
		}
	}
	return headerLen, nil
}

func (c *srtpContext) computeTag(authenticated []byte, roc uint32) []byte {
	mac := hmac.New(sha1.New, c.authKey)
	_, _ = mac.Write(authenticated)
	var rocBuf [4]byte
	binary.BigEndian.PutUint32(rocBuf[:], roc)
	_, _ = mac.Write(rocBuf[:])
	return mac.Sum(nil)[:c.tagLen]
}

// Protect encrypts an RTP packet payload and appends the SRTP authentication tag.
func (c *srtpContext) Protect(rtp []byte) ([]byte, error) {
	headerLen, err := rtpHeaderLength(rtp)
	if err != nil {
		return nil, err
	}
	seq := binary.BigEndian.Uint16(rtp[2:4])
	ssrc := binary.BigEndian.Uint32(rtp[8:12])

	c.mu.Lock()
	if !c.rocInited {
		c.rocInited = true
		c.sl = seq
		c.roc = 0
	} else if seq < c.sl && c.sl-seq > 0x8000 {
		c.roc++
	}
	if seq > c.sl || c.sl-seq > 0x8000 {
		c.sl = seq
	}
	roc := c.roc
	c.mu.Unlock()

	out := make([]byte, len(rtp)+c.tagLen)
	copy(out[:headerLen], rtp[:headerLen])
	if len(rtp) > headerLen {
		iv := c.buildPacketIV(ssrc, roc, seq)
		stream := cipher.NewCTR(c.block, iv)
		stream.XORKeyStream(out[headerLen:len(rtp)], rtp[headerLen:])
	}
	tag := c.computeTag(out[:len(rtp)], roc)
	copy(out[len(rtp):], tag)
	return out, nil
}

// Unprotect verifies the SRTP authentication tag and decrypts the RTP payload.
func (c *srtpContext) Unprotect(srtp []byte) ([]byte, error) {
	if len(srtp) < 12+c.tagLen {
		return nil, errors.New("sipgateway: SRTP packet too short")
	}
	encLen := len(srtp) - c.tagLen
	enc := srtp[:encLen]
	pktTag := srtp[encLen:]

	headerLen, err := rtpHeaderLength(enc)
	if err != nil {
		return nil, err
	}
	seq := binary.BigEndian.Uint16(enc[2:4])
	ssrc := binary.BigEndian.Uint32(enc[8:12])

	c.mu.Lock()
	roc, updateSL := c.estimateROC(seq)
	expectedTag := c.computeTag(enc, roc)
	if subtle.ConstantTimeCompare(pktTag, expectedTag) != 1 {
		c.mu.Unlock()
		return nil, errors.New("sipgateway: SRTP authentication failed")
	}
	if !c.rocInited {
		c.rocInited = true
		c.sl = seq
		c.roc = roc
	} else if updateSL {
		c.sl = seq
		c.roc = roc
	}
	c.mu.Unlock()

	out := make([]byte, encLen)
	copy(out[:headerLen], enc[:headerLen])
	if encLen > headerLen {
		iv := c.buildPacketIV(ssrc, roc, seq)
		stream := cipher.NewCTR(c.block, iv)
		stream.XORKeyStream(out[headerLen:], enc[headerLen:])
	}
	return out, nil
}

func (c *srtpContext) estimateROC(seq uint16) (uint32, bool) {
	if !c.rocInited {
		return 0, true
	}
	if c.sl < 0x8000 {
		if seq-c.sl > 0x8000 {
			if c.roc > 0 {
				return c.roc - 1, false
			}
			return 0, false
		}
		return c.roc, seq > c.sl
	}
	if c.sl-0x8000 > seq {
		return c.roc + 1, true
	}
	return c.roc, seq > c.sl
}
