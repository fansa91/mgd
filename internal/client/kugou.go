package client

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Kugou 基于酷狗音乐公开接口的客户端（方案A：无需部署中间层）。
// 支持标准版和概念版（lite）。
//
// 关键发现（来自 fansa91/mygo-kgou）：酷狗的 /v5/url 端点要求设备必须
// 先通过 /risk/v3/r_register_dev 注册，获得 DFID。没有 DFID 的请求会
// 返回 "本次请求需要验证"。搜索接口也需要完整的签名。
//
// 注册流程：
//  1. 生成设备指纹（硬件信息，用 GUID 作为 IMEI/UUID）
//  2. 用随机 6 字符 key 做 AES-CBC 加密指纹（AES key = MD5(key)[:16], IV = MD5(key)[16:32]）
//  3. 用 RSA 公钥 (PKCS#1 v1.5) 加密 {aes, uid, token} 作为 p 参数
//  4. POST 到 https://userservice.kugou.com/risk/v3/r_register_dev
//  5. 服务器用同样的 key 加密响应，用同样的 key 解密
//  6. 获得 DFID，后续请求都要带上
//
// 真实端点：
//
//	注册：POST https://userservice.kugou.com/risk/v3/r_register_dev
//	搜索：GET https://gateway.kugou.com/v2/search/song?keyword=...&...&signature=...
//	获取URL：GET https://gateway.kugou.com/v5/url?hash=...&key=...&signature=...
//
// 签名算法（来自 KuGouMusicApi util/helper.js）：
//
//	signatureAndroidParams: MD5(盐 + 排序后的key=value参数串 + body + 盐)
//	signKey: MD5(hash + 盐 + appid + mid + userid)
//
// 设备信息（来自 KuGouMusicApi util/util.js 和 server.js，及 mygo-kgou）：
//
//	guid: UUID v4 格式，用于计算 MID
//	mid: MD5(guid) 作为16进制大整数转10进制字符串
//	dfid: 从注册服务获取，24 位字符串（注册前为空，搜索时用临时值）
//	clienttime: 当前时间戳（秒）
//
// 默认参数：dfid, mid, uuid='-', appid, clientver, clienttime
// 请求头：dfid, clienttime, mid, kg-rc=1, kg-thash=5d816a0, kg-rec=1, kg-rf=B9EDA08A64250DEFFBCADDEE00F8F25F
// User-Agent: Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi
// Quality 表示下载音质。
type Quality string

const (
	// Quality128 128kbps MP3（免费默认）
	Quality128 Quality = "128"
	// Quality320 320kbps MP3
	Quality320 Quality = "320"
	// QualityFLAC 无损 FLAC（约 900kbps）
	QualityFLAC Quality = "flac"
	// QualityHigh 高码率 FLAC（Hi-Res，约 1600kbps）
	QualityHigh Quality = "high"
	// QualityMultitrack 多轨 MKV（各声部独立轨道，约 54MB）
	QualityMultitrack Quality = "multitrack"

	// 以下是酷狗的「魔法音乐」——AI 人声/乐器分离，各声部单独成轨：
	QualityPiano     Quality = "magic_piano"     // 钢琴伴奏
	QualityAcappella Quality = "magic_acappella" // 纯人声（伴奏消除）
	QualitySubwoofer Quality = "magic_subwoofer" // 低音/鼓点
	QualityAncient   Quality = "magic_ancient"   // 尤克里里风格伴奏
	QualityDJ        Quality = "magic_dj"        // DJ 风格伴奏
	QualitySurnay    Quality = "magic_surnay"    // 苏纳笛风格伴奏
)

type Kugou struct {
	// lastCoverURL 保存最近一次 getPrivURL 返回的封面地址，
	// 供 GetSongInfo 填入 Song.CoverURL。
	lastCoverURL string

	// quality 下载音质，默认 128。
	quality Quality

	// albumAudioID 是歌曲的 album_audio_id。高音质（flac/high/320）
	// 必须带上它，否则服务端会忽略 qualities 并降级回 128k。
	albumAudioID string
	baseURL      string
	http         *http.Client
	cookie       string
	isLite       bool // 酷狗概念版
	// 设备标识，在整个客户端生命周期中保持一致
	guid   string
	mid    string
	dfid   string // 注册前为空，注册后由服务器分配
	dev    string // 10 位开发设备标识
	mac    string // MAC 地址
	auth   string // 风控验证令牌，来自 /v1/user_verify
	rsaKey *rsa.PublicKey
}

// DeviceState 是可持久化的设备身份（对应 KuGouMusicApi server.js 注入的 Cookie）。
type DeviceState struct {
	GUID string `json:"guid"`
	MID  string `json:"mid"`
	DFID string `json:"dfid"`
	DEV  string `json:"dev"`
	MAC  string `json:"mac"`
}

// DeviceState 返回当前设备身份，便于保存到配置文件。
func (k *Kugou) DeviceState() DeviceState {
	return DeviceState{
		GUID: k.guid,
		MID:  k.mid,
		DFID: k.dfid,
		DEV:  k.dev,
		MAC:  k.mac,
	}
}

// SetDeviceState 恢复已保存的设备身份（使验证码与登录使用同一设备）。
func (k *Kugou) SetDeviceState(st DeviceState) {
	if st.GUID != "" {
		k.guid = st.GUID
	}
	if st.MID != "" {
		k.mid = st.MID
	}
	if st.DFID != "" {
		k.dfid = st.DFID
	}
	if st.DEV != "" {
		k.dev = st.DEV
	}
	if st.MAC != "" {
		k.mac = st.MAC
	}
}

const (
	kugouSaltStandard        = "OIlwieks28dk2k092lksi2UIkp"
	kugouSaltLite            = "LnT6xpN3khm36zse0QzvmgTZ3waWdRSA"
	kugouSignKeySaltStandard = "57ae12eb6890223e355ccfcb74edf70d"
	kugouSignKeySaltLite     = "185672dd44712f60bb1736df5a377e82"
	kugouAppIDStandard       = "1005"
	kugouAppIDLite           = "3116"
	kugouClientVerStandard   = "20489"
	kugouClientVerLite       = "11440"
	kugouClientVerURL        = "11430" // song_url.js 中硬编码
	registerHost             = "https://userservice.kugou.com"
	registerPath             = "/risk/v3/r_register_dev"

	// 概念版登录用到的固定 AES 密钥/IV（对应 KuGouMusicApi module/login_cellphone.js）。
	liteT1Key = "5e4ef500e9597fe004bd09a46d8add98"
	liteT1IV  = "04bd09a46d8add98"
	liteT2Key = "fd14b35e3f81af3817a20ae7adae7020"
	liteT2IV  = "17a20ae7adae7020"
)

// 酷狗设备注册的 RSA 公钥（来自 KuGouMusicApi util/crypto.js）。
// 标准版 publicRasKey，概念版 publicLiteRasKey —— 两者不可混用，否则服务端报 "rsa failure"。
const registerPublicKey = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDIAG7QOELSYoIJvTFJhMpe1s/gbjDJX51HBNnEl5HXqTW6lQ7LC8jr9fWZTwusknp+sVGzwd40MwP6U5yDE27M/X1+UR4tvOGOqp94TJtQ1EPnWGWXngpeIW5GxoQGao1rmYWAu6oi1z9XkChrsUdC6DJE5E221wf/4WLFxwAtRQIDAQAB
-----END PUBLIC KEY-----`

// 概念版（lite）设备注册的 RSA 公钥。
const registerPublicKeyLite = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDECi0Np2UR87scwrvTr72L6oO01rBbbBPriSDFPxr3Z5syug0O24QyQO8bg27+0+4kBzTBTBOZ/WWU0WryL1JSXRTXLgFVxtzIY41Pe7lPOgsfTCn5kZcvKhYKJesKnnJDNr5/abvTGf+rHG3YRwsCHcQ08/q6ifSioBszvb3QiwIDAQAB
-----END PUBLIC KEY-----`

func (k *Kugou) salt() string {
	if k.isLite {
		return kugouSaltLite
	}
	return kugouSaltStandard
}

func (k *Kugou) appID() string {
	if k.isLite {
		return kugouAppIDLite
	}
	return kugouAppIDStandard
}

func (k *Kugou) clientVer() string {
	if k.isLite {
		return kugouClientVerLite
	}
	return kugouClientVerStandard
}

func (k *Kugou) signKeySalt() string {
	if k.isLite {
		return kugouSignKeySaltLite
	}
	return kugouSignKeySaltStandard
}

func (k *Kugou) pageID() string {
	if k.isLite {
		return "967177915"
	}
	return "151369488"
}

func (k *Kugou) ppageID() string {
	if k.isLite {
		return "356753938,823673182,967485191"
	}
	return "463467626,350369493,788954147"
}

func (k *Kugou) pid() string {
	if k.isLite {
		return "411"
	}
	return "2"
}

func NewKugou(opt Option) *Kugou {
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	// KuGouMusicApi server.js：guid = MD5(UUID)，mid = calculateMid(guid)（即两次 MD5）。
	guid := md5Hash(generateGUID())
	// 标准版与概念版使用不同的 RSA 公钥，混用会被服务端拒绝（"rsa failure"）。
	pubKey := registerPublicKey
	if opt.IsLite {
		pubKey = registerPublicKeyLite
	}
	rsaKey, err := loadRSAPublicKey(pubKey)
	if err != nil {
		// RSA 公钥是编译期常量，解析失败意味着代码或常量被改坏了，
		// 此时后续 rsaSeal 会 NPE，提前 panic 更容易定位。
		panic(fmt.Sprintf("kugou: 加载 RSA 公钥失败: %v", err))
	}
	return &Kugou{
		baseURL: strings.TrimRight(opt.BaseURL, "/"),
		http:    &http.Client{Timeout: timeout},
		cookie:  opt.Cookie,
		isLite:  opt.IsLite,
		guid:    guid,
		mid:     calculateMid(guid),
		dev:     randomString(10),
		mac:     fakeMAC(),
		// dfid starts empty; obtained by registering with KuGou's risk service.
		rsaKey: rsaKey,
	}
}

// md5Hash 计算 MD5 哈希（32位小写hex）。
func md5Hash(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// calculateMid 计算设备 MID：MD5(guid) 作为16进制大整数转10进制字符串。
// 对应 KuGouMusicApi util/util.js 中的 calculateMid。
func calculateMid(guid string) string {
	hash := md5Hash(guid)
	bi, _ := new(big.Int).SetString(hash, 16)
	return bi.String()
}

// generateGUID 生成 UUID v4 格式的 GUID（对应 KuGouMusicApi util/getGuid）。
func generateGUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// randomString 生成随机字符串（对应 KuGouMusicApi util/randomString）。
// 字符池: 1234567890ABCDEFGHIJKLMNOPQRSTUVWXYZ
// 使用 crypto/rand 保证不可预测（设备标识是安全敏感值）。
func randomString(length int) string {
	keyString := "1234567890ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	keyStringArr := []byte(keyString)
	result := make([]byte, length)
	for i := 0; i < length; i++ {
		n := len(keyStringArr)
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			// crypto/rand 读取失败极罕见，退化为固定值 0
			result[i] = keyStringArr[0]
		} else {
			val := binary.BigEndian.Uint64(b)
			result[i] = keyStringArr[val%uint64(n)]
		}
	}
	return string(result)
}

// fakeMAC 生成伪造 MAC 地址（对应 mygo-kgou device.go）。
func fakeMAC() string {
	k := strings.ToUpper(randomString(12))
	parts := make([]string, 0, 6)
	for i := 0; i+2 <= len(k); i += 2 {
		parts = append(parts, k[i:i+2])
	}
	return strings.Join(parts, ":")
}

// loadRSAPublicKey 加载 PEM 格式的 RSA 公钥。
func loadRSAPublicKey(pemStr string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("kugou: failed to parse PEM block")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("kugou: not an RSA public key")
	}
	return key, nil
}

// pkcs7Pad 填充到块大小倍数。
func pkcs7Pad(b []byte, size int) []byte {
	n := size - len(b)%size
	return append(b, bytes.Repeat([]byte{byte(n)}, n)...)
}

// pkcs7Unpad 移除填充。
func pkcs7Unpad(b []byte, size int) ([]byte, error) {
	if len(b) == 0 || len(b)%size != 0 {
		return nil, errors.New("kugou: ciphertext is not a whole number of blocks")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > size || n > len(b) {
		return nil, errors.New("kugou: bad padding")
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errors.New("kugou: bad padding byte")
		}
	}
	return b[:len(b)-n], nil
}

// aesCBCEncrypt AES-CBC 加密。
func aesCBCEncrypt(plain, key, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain = pkcs7Pad(plain, block.BlockSize())
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, plain)
	return out, nil
}

// aesCBCDecrypt AES-CBC 解密。
func aesCBCDecrypt(sealed, key, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) == 0 || len(sealed)%block.BlockSize() != 0 {
		return nil, errors.New("kugou: ciphertext is not a whole number of blocks")
	}
	out := make([]byte, len(sealed))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, sealed)
	return pkcs7Unpad(out, block.BlockSize())
}

// seal 使用随机 6 字符 key 做 AES-CBC 加密（对应 mygo-kgou seal）。
// 返回 {key, base64(ciphertext)}。
func seal(plain []byte) (sealed, error) {
	key := strings.ToLower(randomString(6))
	sum := md5Hash(key)
	out, err := aesCBCEncrypt(plain, []byte(sum[:16]), []byte(sum[16:32]))
	if err != nil {
		return sealed{}, err
	}
	return sealed{Key: key, Body: base64.StdEncoding.EncodeToString(out)}, nil
}

// open 使用 key 解密 base64 密文（对应 mygo-kgou open）。
func open(body string, key string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, err
	}
	return openRaw(raw, key)
}

// openRaw 使用 key 解密原始字节（对应 mygo-kgou openRaw）。
// 设备注册服务的响应不是 base64，而是直接加密的字节。
func openRaw(raw []byte, key string) ([]byte, error) {
	sum := md5Hash(key)
	return aesCBCDecrypt(raw, []byte(sum[:16]), []byte(sum[16:32]))
}

// rsaSeal 使用 RSA 公钥 (PKCS#1 v1.5，对应 mygo-kgou rsaSeal) 加密，返回小写 hex。
// 用于设备注册的 p 参数。
func rsaSeal(key *rsa.PublicKey, data []byte) (string, error) {
	out, err := rsa.EncryptPKCS1v15(rand.Reader, key, data)
	if err != nil {
		return "", err
	}
	return strings.ToLower(hex.EncodeToString(out)), nil
}

// rsaSealRaw 使用 RSA 公钥做手动模幂运算（前导零填充，无 PKCS#1 填充），
// 返回大写 hex。对应 mygo-kgou rsaSealRaw / cryptoRSAEncrypt。
// 用于登录接口的 pk 参数。
func rsaSealRaw(key *rsa.PublicKey, data []byte) (string, error) {
	size := (key.N.BitLen() + 7) / 8
	if len(data) > size {
		return "", errors.New("kugou: the payload is bigger than the key")
	}
	// JS cryptoRSAEncrypt 使用左对齐填充：
	//   padded = new Uint8Array(keyLength); padded.set(buffer)
	// 即明文字节从左侧开始排列，右侧补零。
	// 这与右对齐（copy(padded[size-len(data):], data)）得到的数值不同，
	// 会导致服务端解不开 pk -> error_code=20006。
	padded := make([]byte, size)
	copy(padded, data)
	m := new(big.Int).SetBytes(padded)
	c := new(big.Int).Exp(m, big.NewInt(int64(key.E)), key.N)
	out := c.Bytes()
	hexed := hex.EncodeToString(out)
	for len(hexed) < size*2 {
		hexed = "0" + hexed
	}
	return strings.ToUpper(hexed), nil
}

type sealed struct {
	Key  string
	Body string
}

// kugouSearchResp 对应 /v2/search/song 的响应。
type kugouSearchResp struct {
	Status    int    `json:"status"`
	ErrorCode int    `json:"error_code"`
	ErrorMsg  string `json:"error_msg"`
	Data      struct {
		Lists []struct {
			SongName   string `json:"SongName"`
			SingerName string `json:"SingerName"`
			AlbumName  string `json:"AlbumName"`
			FileHash   string `json:"FileHash"`
			HQFileHash string `json:"HQFileHash"`
			SQFileHash string `json:"SQFileHash"`
			ExtName    string `json:"ExtName"`
			Duration   int    `json:"Duration"`
			Bitrate    int    `json:"Bitrate"`
			AlbumID    string `json:"AlbumID"`
			Singers    []struct {
				Name string `json:"name"`
				ID   int    `json:"id"`
			} `json:"Singers"`
		} `json:"lists"`
	} `json:"data"`
}

// kugouURLResp 对应 /v5/url 的响应。
type kugouURLResp struct {
	Status    int    `json:"status"`
	ErrorCode int    `json:"error_code"`
	ErrorMsg  string `json:"error_msg"`
	Data      struct {
		URL      []string `json:"url"`
		ExtName  string   `json:"extName"`
		BitRate  int      `json:"bitRate"`
		FileSize int64    `json:"fileSize"`
		Msg      string   `json:"msg"`
	} `json:"data"`
}

// registerFingerprint 是酷狗风控服务要求的设备指纹（对应 mygo-kgou dfid.go）。
type registerFingerprint struct {
	AvailableRamSize   int64  `json:"availableRamSize"`
	AvailableRomSize   int64  `json:"availableRomSize"`
	AvailableSDSize    int64  `json:"availableSDSize"`
	BasebandVer        string `json:"basebandVer"`
	BatteryLevel       int    `json:"batteryLevel"`
	BatteryStatus      int    `json:"batteryStatus"`
	Brand              string `json:"brand"`
	BuildSerial        string `json:"buildSerial"`
	Device             string `json:"device"`
	IMEI               string `json:"imei"`
	IMSI               string `json:"imsi"`
	Manufacturer       string `json:"manufacturer"`
	UUID               string `json:"uuid"`
	Accelerometer      bool   `json:"accelerometer"`
	AccelerometerValue string `json:"accelerometerValue"`
	Gravity            bool   `json:"gravity"`
	GravityValue       string `json:"gravityValue"`
	Gyroscope          bool   `json:"gyroscope"`
	GyroscopeValue     string `json:"gyroscopeValue"`
	Light              bool   `json:"light"`
	LightValue         string `json:"lightValue"`
	Magnetic           bool   `json:"magnetic"`
	MagneticValue      string `json:"magneticValue"`
	Orientation        bool   `json:"orientation"`
	OrientationValue   string `json:"orientationValue"`
	Pressure           bool   `json:"pressure"`
	PressureValue      string `json:"pressureValue"`
	StepCounter        bool   `json:"step_counter"`
	StepCounterValue   string `json:"stepCounterValue"`
	Temperature        bool   `json:"temperature"`
	TemperatureValue   string `json:"temperatureValue"`
}

// registerResponse 是注册端点的响应（加密后）。
type registerResponse struct {
	Status int             `json:"status"`
	Data   json.RawMessage `json:"data"`
}

// ensureDFID 注册设备并获取 DFID（对应 mygo-kgou dfid.go Register）。
// 酷狗的 /v5/url 端点要求设备必须先注册，否则返回 "本次请求需要验证"。
func (k *Kugou) ensureDFID() error {
	if k.dfid != "" {
		return nil
	}

	// 构建设备指纹
	fp := registerFingerprint{
		AvailableRamSize:   4983533568,
		AvailableRomSize:   48114719,
		AvailableSDSize:    48114717,
		BasebandVer:        "unknown",
		BatteryLevel:       100,
		BatteryStatus:      3,
		Brand:              "Redmi",
		BuildSerial:        "unknown",
		Device:             "marble",
		IMEI:               k.guid,
		IMSI:               "",
		Manufacturer:       "Xiaomi",
		UUID:               k.guid,
		Accelerometer:      true,
		AccelerometerValue: "",
		Gravity:            true,
		GravityValue:       "",
		Gyroscope:          true,
		GyroscopeValue:     "",
		Light:              true,
		LightValue:         "",
		Magnetic:           true,
		MagneticValue:      "",
		Orientation:        true,
		OrientationValue:   "",
		Pressure:           true,
		PressureValue:      "",
		StepCounter:        true,
		StepCounterValue:   "",
		Temperature:        true,
		TemperatureValue:   "",
	}

	plain, err := json.Marshal(fp)
	if err != nil {
		return err
	}

	// 用随机 6 字符 key 做 AES-CBC 加密指纹
	s, err := seal(plain)
	if err != nil {
		return err
	}

	// 用 RSA 公钥加密 {aes, uid, token} 作为 p 参数
	portrait := fmt.Sprintf(`{"aes":"%s","uid":%d,"token":"%s"}`, s.Key, 0, "")
	p, err := rsaSeal(k.rsaKey, []byte(portrait))
	if err != nil {
		return err
	}

	// 默认设备参数（KuGouMusicApi util/request.js 会自动注入）
	now := fmt.Sprintf("%d", time.Now().Unix())
	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": now,
		"part":       "1",
		"platid":     "1",
		"p":          p,
	}

	// 签名对 query 参数 + 请求体（base64 密文）一起计算
	// 对应 JS: signatureAndroidParams(params, data)，data 即请求体字符串。
	signature := signatureAndroidParams(params, s.Body, k.salt())
	params["signature"] = signature

	u, _ := url.Parse(registerHost + registerPath)
	q := u.Query()
	for key, val := range params {
		q.Set(key, val)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodPost, u.String(), strings.NewReader(s.Body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", now)
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return fmt.Errorf("register request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read register body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("register status %d: %s", resp.StatusCode, string(respBody))
	}

	// 用同样的 key 解密响应原始字节（服务端返回的是加密字节，不是 base64）
	decrypted, err := openRaw(respBody, s.Key)
	if err != nil {
		// 有些版本返回明文 JSON，尝试直接解析
		decrypted = respBody
	}

	var parsed registerResponse
	if err := json.Unmarshal(decrypted, &parsed); err != nil {
		// 明文 JSON 也不是预期格式：注册失败，用随机 dfid 兜底
		fmt.Printf("⚠️  设备注册失败（响应解析错误: %v），降级为随机 dfid，后续请求可能间歇性失败\n", err)
		if os.Getenv("KUGOU_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "[ensureDFID] 原始响应: %s\n", string(decrypted))
		}
		k.dfid = randomString(24)
		return nil
	}
	dfidResp := struct {
		DFID string `json:"dfid"`
	}{}
	if err := json.Unmarshal(parsed.Data, &dfidResp); err == nil && dfidResp.DFID != "" && parsed.Status == 1 {
		k.dfid = dfidResp.DFID
		fmt.Printf("✅ 设备注册成功，dfid=%s\n", k.dfid)
		return nil
	}
	// 注册未成功：记录原因，使用随机 dfid 兜底（服务器仍可能放行部分请求）
	msg := string(parsed.Data)
	if msg == "" {
		msg = "未知错误"
	}
	fmt.Printf("⚠️  设备注册未成功 (status=%d, %s)，降级为随机 dfid，后续请求可能间歇性失败\n", parsed.Status, msg)
	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[ensureDFID] parsed=%+v\n", parsed)
	}
	k.dfid = randomString(24)
	return nil
}

// SetProxy 为本客户端挂上代理。
//
// 云服务器 IP 常被酷狗风控，从本地机器或海外代理走一遍会恢复正常。
// 传空字符串清除代理。
func (k *Kugou) SetProxy(proxyURL string) {
	if proxyURL == "" {
		k.http.Transport = nil
		return
	}
	if u, err := ParseProxyURL(proxyURL); err == nil && u != nil {
		k.http.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
	}
}

// SetQuality 设置下载音质（128 / 320 / flac / high）。
func (k *Kugou) SetQuality(q Quality) {
	switch q {
	case Quality320, QualityFLAC, QualityHigh, QualityMultitrack,
		QualityPiano, QualityAcappella, QualitySubwoofer,
		QualityAncient, QualityDJ, QualitySurnay:
		k.quality = q
	default:
		k.quality = Quality128
	}
}

// Quality 返回当前下载音质。
func (k *Kugou) Quality() Quality {
	if k.quality == "" {
		return Quality128
	}
	return k.quality
}

func (k *Kugou) Name() string {
	if k.isLite {
		return "酷狗音乐(概念版)"
	}
	return "酷狗音乐"
}

// deviceCookie 返回设备身份 Cookie（对应 KuGouMusicApi server.js 注入的字段）。
func (k *Kugou) deviceCookie() string {
	platform := ""
	if k.isLite {
		platform = "lite"
	}
	parts := []string{
		"dfid=" + k.dfid,
		"KUGOU_API_MID=" + k.mid,
		"KUGOU_API_GUID=" + k.guid,
		"KUGOU_API_DEV=" + k.dev,
		"KUGOU_API_MAC=" + k.mac,
	}
	if platform != "" {
		parts = append(parts, "KUGOU_API_PLATFORM="+platform)
	}
	return strings.Join(parts, "; ")
}

func (k *Kugou) Search(keyword string) ([]Song, error) {
	// 搜索接口需要签名（来自 mygo-kgou client.go do 方法），包含基础参数
	// dfid 在注册前为空，使用临时随机值用于签名计算
	dfid := k.dfid
	if dfid == "" {
		dfid = randomString(24)
	}
	now := fmt.Sprintf("%d", time.Now().Unix())
	params := map[string]string{
		"dfid":            dfid,
		"mid":             k.mid,
		"uuid":            "-",
		"appid":           k.appID(),
		"clientver":       k.clientVer(),
		"clienttime":      now,
		"keyword":         keyword,
		"page":            "1",
		"pagesize":        "30",
		"platform":        "AndroidFilter",
		"iscorrection":    "1",
		"privilegefilter": "0",
		"area_code":       "1",
		"dopicfull":       "1",
	}

	signature := signatureAndroidParams(params, "", k.salt())
	params["signature"] = signature

	u, _ := url.Parse(k.baseURL + "/v2/search/song")
	q := u.Query()
	for key, val := range params {
		q.Set(key, val)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("x-router", "complexsearch.kugou.com")
	req.Header.Set("dfid", dfid)
	req.Header.Set("clienttime", now)
	req.Header.Set("mid", k.mid)
	req.Header.Set("kg-rc", "1")
	req.Header.Set("kg-thash", "5d816a0")
	req.Header.Set("kg-rec", "1")
	req.Header.Set("kg-rf", "B9EDA08A64250DEFFBCADDEE00F8F25F")
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read search body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search status %d: %s", resp.StatusCode, string(body))
	}

	var parsed kugouSearchResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse search json: %w", err)
	}
	if parsed.Status != 1 {
		return nil, fmt.Errorf("search status %d: %s", parsed.Status, parsed.ErrorMsg)
	}

	songs := make([]Song, 0, len(parsed.Data.Lists))
	for _, s := range parsed.Data.Lists {
		artist := s.SingerName
		if artist == "" && len(s.Singers) > 0 {
			artist = s.Singers[0].Name
		}
		// 优先使用 FileHash（128k）作为歌曲 ID，供 GetSongURL 使用
		songID := strings.ToLower(s.FileHash)
		if songID == "" {
			songID = strings.ToLower(s.HQFileHash)
		}
		songs = append(songs, Song{
			ID:        songID,
			Title:     s.SongName,
			Artist:    artist,
			Album:     s.AlbumName,
			Platform:  k.Name(),
			Duration:  s.Duration,
			FetchedAt: nowUTC(),
		})
	}
	return songs, nil
}

func (k *Kugou) GetSongURL(songID string) (string, error) {
	// 优先走 /v6/priv_url：它带会员权限，VIP 歌曲也能拿到地址。
	// 失败再退回 /v5/url 预览接口。
	playURL, privErr := k.getPrivURL(songID)
	if privErr == nil {
		return playURL, nil
	}
	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[GetSongURL] priv_url 失败，回退 /v5/url: %v\n", privErr)
	}
	// 加密容器（mgg/mflac）只有 priv_url 知道，回退到 /v5/url 也拿不到明文，
	// 直接把原因告诉用户。
	if strings.Contains(privErr.Error(), "加密") {
		return "", privErr
	}

	// 先确保设备已注册（获取 DFID）
	if err := k.ensureDFID(); err != nil {
		return "", fmt.Errorf("device registration: %w", err)
	}

	// 使用客户端级别的设备标识，与 Search 保持一致
	clienttime := fmt.Sprintf("%d", time.Now().Unix())

	// 参数与 MakcRe/KuGouMusicApi module/song_url.js 完全一致：
	//   page_id / ppage_id / pid 是固定值，不能用随机值。
	params := map[string]string{
		"dfid":           k.dfid,
		"mid":            k.mid,
		"uuid":           "-",
		"appid":          k.appID(),
		"clienttime":     clienttime,
		"hash":           strings.ToLower(songID),
		"quality":        "128",
		"album_id":       "0",
		"area_code":      "1",
		"ssa_flag":       "is_fromtrack",
		"version":        "11430",
		"page_id":        kugouPageIDLite, // 始终用 Lite 参数（见常量定义处说明），不分标准/概念版
		"album_audio_id": "0",
		"behavior":       "play",
		"pid":            kugouPIDLite, // 同上
		"cmd":            "26",
		"pidversion":     "3001",
		"IsFreePart":     "0",
		"ppage_id":       kugouPPageIDLite,
		"cdnBackup":      "1",
		"module":         "",
		"clientver":      kugouClientVerURL,
	}

	// encryptKey: true —— signKey(hash, mid, userid, appid)。
	// 注意 userid 取 params 里的值（未登录为 0）。
	userid := "0"
	if v, ok := params["userid"]; ok && v != "" {
		userid = v
	}
	params["key"] = signKey(strings.ToLower(songID), k.mid, userid, k.appID(), k.signKeySalt())

	// 注意：MakcRe 的 module/song_url.js 里写的 `notSign: true` 并不是
	// util/request.js 支持的选项（它只认 `notSignature`），所以该接口
	// 实际上**仍然会计算 signature**。少了签名会得到
	// {"errcode":"20006","status":0,"errmsg":"err signature"}。
	signature := signatureAndroidParams(params, "", k.salt())
	params["signature"] = signature

	u, _ := url.Parse(k.baseURL + "/v5/url")
	q := u.Query()
	for key, val := range params {
		q.Set(key, val)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("x-router", "trackercdn.kugou.com")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", clienttime)
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("url request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read url body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("url status %d: %s", resp.StatusCode, string(body))
	}

	var parsed kugouURLResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("parse url json: %w", err)
	}
	if parsed.ErrorCode != 0 {
		return "", fmt.Errorf("url error_code %d: %s", parsed.ErrorCode, parsed.ErrorMsg)
	}
	if len(parsed.Data.URL) == 0 || parsed.Data.URL[0] == "" {
		return "", fmt.Errorf("no playable url for song %s", songID)
	}
	urlStr := parsed.Data.URL[0]
	urlStr = strings.Replace(urlStr, "http://", "https://", 1)
	return urlStr, nil
}

// privItem 描述 /v6/priv_url 返回的单个音质条目。
type privItem struct {
	URL          []string        `json:"url"`
	BackupURL    []string        `json:"backup_url"`
	Quality      string          `json:"quality"`
	TimeLength   int64           `json:"timelength"`
	ErrNo        int             `json:"_errno"`
	ErrMsg       string          `json:"_msg"`
	Privilege    int             `json:"privilege"`
	PayType      int             `json:"pay_type"`
	AlbumAudioID json.RawMessage `json:"album_audio_id"`
	Info         struct {
		TrackerURL   []string `json:"tracker_url"`
		EnTrackerURL []string `json:"en_tracker_url"`
		ExtName      string   `json:"extname"`
		EnExtName    string   `json:"en_extname"`
		Bitrate      int      `json:"bitrate"`
		Filesize     int64    `json:"filesize"`
		EnFilesize   int64    `json:"en_filesize"`
		Image        string   `json:"image"`
		ClimaxInfo   struct {
			URL        []string `json:"url"`
			HashOffset struct {
				StartByte int64 `json:"start_byte"`
				EndByte   int64 `json:"end_byte"`
			} `json:"hash_offset"`
		} `json:"climax_info"`
	} `json:"info"`
}

// AlbumAudioIDValue 把 album_audio_id 转成字符串。
// 服务端可能返回数字（32100650）或字符串，两种都要能处理。
func (it privItem) AlbumAudioIDValue() string {
	raw := it.AlbumAudioID
	if len(raw) == 0 {
		return ""
	}
	var num int64
	if err := json.Unmarshal(raw, &num); err == nil {
		return strconv.FormatInt(num, 10)
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str
	}
	return ""
}

// DownloadURL 返回该条目里可用的完整下载地址。
//
// 优先级：climax_info.url（完整 mp3）> tracker_url（FLAC/普通完整音频）
// > 顶层 url > en_tracker_url（加密 mgg，最后才用）。
//
// en_tracker_url 排最后：它是酷狗的加密 mgg 容器，客户端无法直接播放，
// 只有在没有明文地址时才退而求其次。
func (it privItem) DownloadURL() string {
	candidates := [][]string{
		it.Info.ClimaxInfo.URL,
		it.Info.TrackerURL,
		it.URL,
		it.BackupURL,
		it.Info.EnTrackerURL,
	}
	for _, group := range candidates {
		for _, u := range group {
			if u != "" {
				return u
			}
		}
	}
	return ""
}

// IsEncrypted 判断该地址是否为酷狗加密的 mgg 容器。
func (it privItem) IsEncrypted() bool {
	return it.DownloadURL() != "" && strings.Contains(it.DownloadURL(), ".mgg")
}

// probeAlbumAudioID 先用 128k 音质请求一次，取回歌曲的 album_audio_id。
//
// 高音质（flac/high/320）必须带上它，否则服务端会忽略 qualities 字段、
// 直接降级回 128k mp3。
func (k *Kugou) probeAlbumAudioID(songID string) error {
	items, err := k.privURLItems(songID, Quality128, "")
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Info.Image != "" {
			k.lastCoverURL = strings.Replace(item.Info.Image, "{size}", "400", 1)
		}
		if v := item.AlbumAudioIDValue(); v != "" && v != "0" {
			k.albumAudioID = v
			return nil
		}
	}
	return errors.New("未能取得 album_audio_id")
}

// AuthorizeToken 调用 /v1/authorization 换取歌曲级 auth + open_time。
//
// 对应 MakcRe/KuGouMusicApi module/song_auth.js。
// query 里必须同时带 authorization（来自 user_verify）、token、userid，
// 否则服务端返回 parameter incomplete(35002)。
func (k *Kugou) AuthorizeToken(songID, albumAudioID, userVerifyAuth string) (string, int64, error) {
	if userVerifyAuth == "" {
		return "", 0, errors.New("kugou: 缺少 authorization")
	}

	params := map[string]string{
		"dfid":           k.dfid,
		"mid":            k.mid,
		"uuid":           "-",
		"appid":          k.appID(),
		"clientver":      "11561",
		"clienttime":     fmt.Sprintf("%d", time.Now().Unix()),
		"authorization":  userVerifyAuth,
		"module_id":      "51",
		"album_audio_id": albumAudioID,
		"hash":           strings.ToLower(songID),
	}
	token, userid, _, _ := k.authParts()
	if token != "" {
		params["token"] = token
	}
	if userid != "" && userid != "0" {
		params["userid"] = userid
	}
	params["signature"] = signatureAndroidParams(params, "", k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "http://gateway.kugou.com/v1/authorization?" + query.Encode()

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("x-router", "trackercdngz.kugou.com")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", params["clienttime"])
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("歌曲授权请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, fmt.Errorf("读取授权响应失败: %w", err)
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Message string `json:"message"`
		Data    struct {
			Auth     string `json:"auth"`
			OpenTime int64  `json:"open_time"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", 0, fmt.Errorf("解析授权响应失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "歌曲授权失败"
		}
		return "", 0, fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}
	if result.Data.Auth == "" {
		return "", 0, errors.New("kugou: 授权未返回 auth")
	}
	return result.Data.Auth, result.Data.OpenTime, nil
}

// trackerV5URL 调用 /tracker/v5/url —— 这是唯一能拿到**无加密**音频的接口。
//
// 对应 MakcRe/KuGouMusicApi module/song_url_auth.js：
//
//	GET http://gateway.kugou.com/tracker/v5/url
//	params 含 need_ogg=1 / need_m=0 / auth / open_time / quality
//
// 关键点：
//   - 路径是 /tracker/v5/url（不是 /v5/url），且**不能加 x-router 头**
//     （加上 trackercdn.kugou.com 会导致签名校验失败 error_code=20006）
//   - need_ogg=1 时服务端会把 mp3 转成 ogg 容器（明文），128/320 都适用
//   - 响应里 url[] 和 backupUrl[] 都是明文地址
//
// 返回的 url 可能是 .ogg（128/320）或 .flac（flac），都不加密。
func (k *Kugou) trackerV5URL(songID, albumAudioID, auth string, openTime int64, quality string) (string, error) {
	clienttime := fmt.Sprintf("%d", time.Now().Unix())

	dataMap := map[string]string{
		"album_id":       "0",
		"area_code":      "1",
		"module":         "",
		"hash":           strings.ToLower(songID),
		"need_m":         "0",
		"ssa_flag":       "is_fromtrack",
		"version":        "11430",
		"open_time":      fmt.Sprintf("%d", openTime),
		"ptype":          "0",
		"need_ogg":       "1",
		"page_id":        kugouPageIDLite, // 始终用 Lite 参数（见常量定义处说明）
		"auth":           auth,
		"mtype":          "0",
		"quality":        quality,
		"album_audio_id": albumAudioID,
		"behavior":       "play",
		"pid":            kugouPIDLite,
		"module_id":      "51",
		"cmd":            "26",
		"ppage_id":       kugouPPageIDLite,
		"clientver":      "11561",
		"pidversion":     "3001",
		"cdnBackup":      "1",
	}

	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": clienttime,
	}
	token, userid, _, _ := k.authParts()
	if token != "" {
		params["token"] = token
	}
	if userid != "" && userid != "0" {
		params["userid"] = userid
	}
	for key, val := range dataMap {
		params[key] = val
	}

	// encryptKey: true —— signKey(hash, mid, userid, appid)
	params["key"] = signKey(strings.ToLower(songID), k.mid, userid, k.appID(), k.signKeySalt())
	params["signature"] = signatureAndroidParams(params, "", k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "http://gateway.kugou.com/tracker/v5/url?" + query.Encode()

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	// 注意：这里绝对不要加 x-router 头，否则签名校验失败。
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", clienttime)
	req.Header.Set("mid", k.mid)
	req.Header.Set("kg-rc", "1")
	req.Header.Set("kg-thash", "5d816a0")
	req.Header.Set("kg-rec", "1")
	req.Header.Set("kg-rf", "B9EDA08A64250DEFFBCADDEE00F8F25F")
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("tracker/v5/url 请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取 tracker/v5/url 响应失败: %w", err)
	}

	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[tracker_v5_url] %s\n", string(body))
	}

	var result struct {
		Status    int      `json:"status"`
		ErrCode   int      `json:"error_code"`
		Errcode   int      `json:"errcode"`
		Message   string   `json:"message"`
		URL       []string `json:"url"`
		BackupURL []string `json:"backupUrl"`
		ExtName   string   `json:"extName"`
		BitRate   int      `json:"bitRate"`
		FileSize  int64    `json:"fileSize"`
		Hash      string   `json:"hash"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("解析 tracker/v5/url 响应失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "获取播放地址失败"
		}
		return "", fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}

	for _, group := range [][]string{result.URL, result.BackupURL} {
		for _, u := range group {
			if u != "" {
				return u, nil
			}
		}
	}
	return "", fmt.Errorf("kugou: 未返回播放地址 (song=%s quality=%s)", songID, quality)
}

// UserVerifyToken 调用 /v1/user_verify 换取风控 auth 令牌。
//
// 关键点：query 里必须同时带 token 和 userid，否则服务端报
// "parameter incomplete"(35002) 或 "token invalid"(35005)。
// 返回的 auth 要填进 priv_url 的 tracker_param.auth，否则歌曲会被判
// "Deny: the current behavior of the audio is forbidden."。
func (k *Kugou) UserVerifyToken() (string, error) {
	token, userid, _, _ := k.authParts()
	if token == "" || userid == "0" || userid == "" {
		return "", errors.New("kugou: 缺少 token/userid，无法进行风控验证")
	}

	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
		"module_id":  "51",
		"token":      token,
		"userid":     userid,
	}
	params["signature"] = signatureAndroidParams(params, "", k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "http://gateway.kugou.com/v1/user_verify?" + query.Encode()

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("x-router", "trackercdngz.kugou.com")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", params["clienttime"])
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("风控验证请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取风控验证响应失败: %w", err)
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Message string `json:"message"`
		Data    struct {
			Valid int    `json:"valid"`
			Auth  string `json:"auth"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("解析风控验证响应失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "风控验证失败"
		}
		return "", fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}
	if result.Data.Auth == "" {
		return "", errors.New("kugou: 风控验证未返回 auth")
	}
	return result.Data.Auth, nil
}

// getPrivURL 调用 /v6/priv_url —— 这才是真正带会员权限的下载链接接口。
//
// 对应 MakcRe/KuGouMusicApi module/song_url_new.js：
//
//	POST http://gateway.kugou.com/v6/priv_url
//	header x-router: tracker.kugou.com
//	body 带 token / userid / vip / tracker_param.key 等字段。
//
// /v5/url 只是预览接口，对 VIP 歌曲会返回 fail_process:["pkg","buy"]。
func (k *Kugou) getPrivURL(songID string) (string, error) {
	// 注意：这里不要清空 lastCoverURL —— getPlainURL 内部的 128k 探测会设置它。

	// 高音质必须带上正确的 album_audio_id，否则服务端会忽略 qualities
	// 并降级回 128k mp3。先用 128k 探测一次拿到它。
	if k.Quality() != Quality128 && k.albumAudioID == "" {
		if err := k.probeAlbumAudioID(songID); err != nil {
			return "", fmt.Errorf("获取 album_audio_id 失败: %w", err)
		}
	}

	// /tracker/v5/url 是唯一能拿到**无加密**音频的接口：
	//   128 / 320 -> 明文 ogg（need_ogg=1 时服务端转 ogg 容器）
	//   flac      -> 明文 flac
	// 而 /v6/priv_url 对 320/high 只给加密的 mgg/mflac。
	// 所以优先走 tracker，失败再回退 priv_url。
	if u, err := k.getPlainURL(songID); err == nil {
		return u, nil
	} else if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[getPrivURL] tracker/v5/url 失败，回退 priv_url: %v\n", err)
	}

	items, err := k.privURLItems(songID, k.Quality(), k.albumAudioID)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", fmt.Errorf("no playable url for song %s", songID)
	}

	// 选音质最高且有地址的条目。
	qualityRank := map[string]int{
		"viper_clear": 9, "viper_tape": 8, "viper_atmos": 7,
		"high": 6, "flac": 5, "multitrack": 4, "320": 3, "128": 2,
	}
	bestURL := ""
	bestRank := -1
	lastErr := ""
	for _, item := range items {
		if item.ErrMsg != "" {
			lastErr = item.ErrMsg
		}
		u := item.DownloadURL()
		if u == "" {
			continue
		}
		if r := qualityRank[item.Quality]; r > bestRank {
			bestRank = r
			bestURL = u
			if item.Info.Image != "" {
				k.lastCoverURL = strings.Replace(item.Info.Image, "{size}", "400", 1)
			}
		}
	}

	if bestURL == "" {
		if lastErr != "" {
			return "", fmt.Errorf("no playable url for song %s: %s", songID, lastErr)
		}
		return "", fmt.Errorf("no playable url for song %s", songID)
	}

	// 320k / high 音质只提供加密的 mgg / mflac 容器（酷狗客户端专有加密，
	// 密钥在 info.en_ekey 里，非标准 AES，无法在通用播放器里播放）。
	// 这种情况明确告诉用户，避免下到一个打不开的文件。
	// （multitrack / magic_* 系列返回的是明文 mp3/mkv，不走这个分支。）
	if strings.Contains(bestURL, ".mgg") || strings.Contains(bestURL, ".mflac") {
		return "", fmt.Errorf(
			"音质 %s 只提供酷狗加密的 %s 容器（.mgg/.mflac），无法直接播放；"+
				"请改用 -quality flac（无损明文）或 -quality 128（普通 mp3）",
			k.Quality(), strings.TrimPrefix(filepath.Ext(bestURL), "."))
	}

	// 注意：酷狗 CDN 域名（fs.youthandroid*.kugou.com）的证书没有覆盖这些
	// 主机名，走 https 会触发 hostname mismatch，所以这里保留服务端给的 http。
	return bestURL, nil
}

// getPlainURL 通过 /tracker/v5/url 拿无加密的播放地址。
//
// 流程：user_verify -> auth；authorization -> 歌曲级 auth + open_time；
// tracker/v5/url -> 明文 ogg / flac 地址。
func (k *Kugou) getPlainURL(songID string) (string, error) {
	// multitrack / magic_* 系列只有 priv_url 提供，tracker 不支持。
	switch k.Quality() {
	case QualityMultitrack, QualityPiano, QualityAcappella,
		QualitySubwoofer, QualityAncient, QualityDJ, QualitySurnay:
		return "", errors.New("该音质仅 priv_url 提供")
	}

	// tracker/v5/url 需要 album_audio_id；顺带从 128k 探测里拿封面地址。
	if k.albumAudioID == "" {
		if err := k.probeAlbumAudioID(songID); err != nil {
			return "", fmt.Errorf("获取 album_audio_id 失败: %w", err)
		}
	}

	uvAuth, err := k.UserVerifyToken()
	if err != nil {
		return "", err
	}
	auth, openTime, err := k.AuthorizeToken(songID, k.albumAudioID, uvAuth)
	if err != nil {
		return "", err
	}
	return k.trackerV5URL(songID, k.albumAudioID, auth, openTime, string(k.Quality()))
}

// privURLItems 调用 /v6/priv_url 并返回解析后的音质条目。
//
// albumAudioID 传空字符串表示不带该字段；此时服务端会忽略 qualities
// 并返回默认的 128k 条目。
func (k *Kugou) privURLItems(songID string, quality Quality, albumAudioID string) ([]privItem, error) {
	if err := k.ensureDFID(); err != nil {
		return nil, fmt.Errorf("设备注册失败: %w", err)
	}

	token, userid, vipType, vipToken := k.authParts()

	// 先过风控拿 auth，否则服务端会返回
	// "Deny: the current behavior of the audio is forbidden."
	auth, err := k.UserVerifyToken()
	if err != nil {
		return nil, fmt.Errorf("风控验证失败: %w", err)
	}

	clienttimeMs := time.Now().UnixMilli()

	// tracker_param.key = MD5(hash + 概念版 signKey 盐 + appid + mid + userid)
	trackerKey := signKey(strings.ToLower(songID), k.mid, userid, k.appID(), k.signKeySalt())

	bodyMap := struct {
		AreaCode  string   `json:"area_code"`
		Behavior  string   `json:"behavior"`
		Qualities []string `json:"qualities"`
		Resource  struct {
			AlbumAudioID  string `json:"album_audio_id"`
			CollectListID string `json:"collect_list_id"`
			CollectTime   int64  `json:"collect_time"`
			Hash          string `json:"hash"`
			ID            int    `json:"id"`
			PageID        int    `json:"page_id"`
			Type          string `json:"type"`
		} `json:"resource"`
		Token        string `json:"token"`
		TrackerParam struct {
			AllM        int    `json:"all_m"`
			Auth        string `json:"auth"`
			IsFreePart  int    `json:"is_free_part"`
			Key         string `json:"key"`
			ModuleID    int    `json:"module_id"`
			NeedClimax  int    `json:"need_climax"`
			NeedXcdn    int    `json:"need_xcdn"`
			OpenTime    string `json:"open_time"`
			Pid         string `json:"pid"`
			PidVersion  string `json:"pidversion"`
			PrivVipType string `json:"priv_vip_type"`
			VipToken    string `json:"viptoken"`
		} `json:"tracker_param"`
		UserID string `json:"userid"`
		VIP    int    `json:"vip"`
	}{
		AreaCode:  "1",
		Behavior:  "play",
		Qualities: []string{string(quality)},
		Token:     token,
		UserID:    userid,
		VIP:       vipType,
	}
	bodyMap.Resource.AlbumAudioID = albumAudioID
	bodyMap.Resource.CollectListID = "3"
	bodyMap.Resource.CollectTime = clienttimeMs
	bodyMap.Resource.Hash = strings.ToLower(songID)
	bodyMap.Resource.Type = "audio"
	bodyMap.TrackerParam.AllM = 1
	bodyMap.TrackerParam.Auth = auth
	bodyMap.TrackerParam.IsFreePart = 0
	bodyMap.TrackerParam.Key = trackerKey
	bodyMap.TrackerParam.NeedClimax = 1
	bodyMap.TrackerParam.NeedXcdn = 1
	bodyMap.TrackerParam.Pid = "411"
	bodyMap.TrackerParam.PidVersion = "3001"
	bodyMap.TrackerParam.PrivVipType = "6"
	bodyMap.TrackerParam.VipToken = vipToken

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, fmt.Errorf("构造 priv_url 请求体失败: %w", err)
	}
	body := string(bodyBytes)

	clienttime := fmt.Sprintf("%d", time.Now().Unix())
	queryParams := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": clienttime,
	}
	queryParams["signature"] = signatureAndroidParams(queryParams, body, k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(queryParams))
	for key := range queryParams {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, queryParams[key])
	}
	endpoint := "http://gateway.kugou.com/v6/priv_url?" + query.Encode()

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-router", "tracker.kugou.com")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", clienttime)
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("priv_url request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read priv_url body: %w", err)
	}

	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[priv_url] %s\n", string(respBody))
	}

	var parsed struct {
		Status  int             `json:"status"`
		ErrCode int             `json:"error_code"`
		ErrMsg  string          `json:"error_msg"`
		Errmsg  string          `json:"errmsg"`
		Errcode int             `json:"errcode"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("parse priv_url json: %w (body: %s)", err, string(respBody))
	}

	if parsed.ErrCode != 0 {
		return nil, fmt.Errorf("priv_url error_code %d: %s", parsed.ErrCode, parsed.ErrMsg)
	}
	if parsed.Errcode != 0 {
		return nil, fmt.Errorf("priv_url errcode %d: %s", parsed.Errcode, parsed.Errmsg)
	}
	if parsed.Message != "" {
		return nil, fmt.Errorf("priv_url: %s", parsed.Message)
	}

	// data 可能是数组（每音质一条）或对象。
	var items []privItem
	if len(parsed.Data) > 0 {
		if err := json.Unmarshal(parsed.Data, &items); err != nil {
			var one privItem
			if err2 := json.Unmarshal(parsed.Data, &one); err2 != nil {
				return nil, fmt.Errorf("parse priv_url data: %w (body: %s)", err, string(respBody))
			}
			items = append(items, one)
		}
	}
	return items, nil
}

// RefreshToken 用现有 token 换一个新的登录态。
//
// 对应 MakcRe/KuGouMusicApi module/login_token.js：
//
//	POST http://login.user.kugou.com/v5/login_by_token
//	body 带 p3 / pk / params / t1 / t2 等字段
//
// QR 登录返回的 token 直接拿去用会被服务端判 "token api error"(20018)，
// 需要走一次这个刷新流程才能拿到带 t1 的完整会话。
func (k *Kugou) RefreshToken() (string, error) {
	if err := k.ensureDFID(); err != nil {
		return "", fmt.Errorf("设备注册失败: %w", err)
	}

	token, userid, _, _ := k.authParts()
	if token == "" {
		return "", errors.New("kugou: 没有 token，无法刷新")
	}

	dateNow := time.Now().UnixMilli()

	// p3 = AES({clienttime(秒), token})，概念版固定 key/iv
	p3Plain := fmt.Sprintf(`{"clienttime":%d,"token":"%s"}`, dateNow/1000, token)
	p3 := sealFixed(p3Plain, kugouLiteTokenKey, kugouLiteTokenIV)
	if p3 == "" {
		return "", errors.New("kugou: 加密 p3 失败")
	}

	// params = AES({}) —— 随机 key；响应里的 secu_params 要用这个 key 解开
	paramsSec, err := sealLogin([]byte("{}"))
	if err != nil {
		return "", fmt.Errorf("加密 params 失败: %w", err)
	}

	// pk = cryptoRSAEncrypt({clienttime_ms, key})
	pkData := fmt.Sprintf(`{"clienttime_ms":%d,"key":"%s"}`, dateNow, paramsSec.Key)
	pk, err := rsaSealRaw(k.rsaKey, []byte(pkData))
	if err != nil {
		return "", fmt.Errorf("RSA 加密失败: %w", err)
	}

	// t1 / t2
	t1Plain := fmt.Sprintf("|%d", dateNow)
	if v := k.cookieValue("t1"); v != "" {
		t1Plain = fmt.Sprintf("%s|%d", v, dateNow)
	}
	t1 := sealFixed(t1Plain, liteT1Key, liteT1IV)
	if t1 == "" {
		return "", errors.New("kugou: 加密 t1 失败")
	}
	t2Plain := fmt.Sprintf("%s|0f607264fc6318a92b9e13c65db7cd3c|%s|%s|%d",
		k.guid, k.mac, k.dev, dateNow)
	t2 := sealFixed(t2Plain, liteT2Key, liteT2IV)
	if t2 == "" {
		return "", errors.New("kugou: 加密 t2 失败")
	}

	bodyMap := struct {
		DFID         string `json:"dfid"`
		P3           string `json:"p3"`
		Plat         int    `json:"plat"`
		T1           string `json:"t1"`
		T2           string `json:"t2"`
		T3           string `json:"t3"`
		PK           string `json:"pk"`
		Params       string `json:"params"`
		UserID       string `json:"userid"`
		ClienttimeMs int64  `json:"clienttime_ms"`
		Dev          string `json:"dev,omitempty"`
	}{
		DFID:         k.dfid,
		P3:           p3,
		Plat:         1,
		T1:           t1,
		T2:           t2,
		T3:           "MCwwLDAsMCwwLDAsMCwwLDA=",
		PK:           pk,
		Params:       paramsSec.Body,
		UserID:       userid,
		ClienttimeMs: dateNow,
		Dev:          k.dev,
	}

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return "", fmt.Errorf("构造刷新请求体失败: %w", err)
	}
	body := string(bodyBytes)

	clienttime := fmt.Sprintf("%d", time.Now().Unix())
	queryParams := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": clienttime,
	}
	queryParams["signature"] = signatureAndroidParams(queryParams, body, k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(queryParams))
	for key := range queryParams {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, queryParams[key])
	}
	endpoint := "http://login.user.kugou.com/v5/login_by_token?" + query.Encode()

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Android16-1070-11440-130-0-LOGIN-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", clienttime)
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("刷新 token 请求失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取刷新响应失败: %w", err)
	}

	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[refresh] %s\n", string(respBody))
	}

	var result struct {
		Status  int             `json:"status"`
		ErrCode int             `json:"error_code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("解析刷新响应失败: %w (body: %s)", err, string(respBody))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "刷新失败"
		}
		return "", fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}

	var data struct {
		SecuParams string `json:"secu_params"`
		T1         string `json:"t1"`
		Token      string `json:"token"`
		UserID     int64  `json:"userid"`
		VIPType    int    `json:"vip_type"`
		VIPToken   string `json:"vip_token"`
	}
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return "", fmt.Errorf("解析刷新数据失败: %w (body: %s)", err, string(respBody))
	}

	// secu_params 里可能有真正的 token（用 params 的 key 解开）
	if data.SecuParams != "" {
		if plain, err := openLogin(data.SecuParams, paramsSec.Key); err == nil {
			var obj map[string]interface{}
			if json.Unmarshal(plain, &obj) == nil {
				if v, ok := obj["token"].(string); ok && v != "" {
					data.Token = v
				}
				if v, ok := obj["userid"].(float64); ok && v != 0 {
					data.UserID = int64(v)
				}
			} else {
				text := strings.Trim(strings.TrimSpace(string(plain)), `"`)
				if text != "" && !strings.ContainsAny(text, "{}\n") {
					data.Token = text
				}
			}
		}
	}

	if data.Token == "" {
		return "", fmt.Errorf("kugou: 刷新成功但未返回 token")
	}

	parts := []string{
		fmt.Sprintf("token=%s", data.Token),
		fmt.Sprintf("userid=%d", data.UserID),
	}
	if data.T1 != "" {
		parts = append(parts, fmt.Sprintf("t1=%s", data.T1))
	}
	if data.VIPType != 0 {
		parts = append(parts, fmt.Sprintf("vip_type=%d", data.VIPType))
	}
	if data.VIPToken != "" {
		parts = append(parts, fmt.Sprintf("vip_token=%s", data.VIPToken))
	}
	return strings.Join(parts, "; "), nil
}

// cookieValue 从 Cookie 字符串里取某个字段的值。
func (k *Kugou) cookieValue(name string) string {
	for _, part := range strings.Split(k.cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.Index(part, "=")
		if idx < 0 {
			continue
		}
		if strings.TrimSpace(part[:idx]) == name {
			return strings.TrimSpace(part[idx+1:])
		}
	}
	return ""
}

// authParts 从 Cookie 里拆出 token / userid / vip_type / vip_token。
func (k *Kugou) authParts() (token, userid string, vipType int, vipToken string) {
	userid = "0"
	for _, part := range strings.Split(k.cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.Index(part, "=")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(part[:idx])
		value := strings.TrimSpace(part[idx+1:])
		switch name {
		case "token":
			token = value
		case "userid", "kgmid":
			if value != "" && value != "0" {
				userid = value
			}
		case "vip_type":
			fmt.Sscanf(value, "%d", &vipType)
		case "vip_token":
			vipToken = value
		}
	}
	return
}

func (k *Kugou) GetSongInfo(songID string) (*Song, error) {
	url, err := k.GetSongURL(songID)
	if err != nil {
		return nil, err
	}
	return &Song{
		ID:        songID,
		Platform:  k.Name(),
		URL:       url,
		CoverURL:  k.lastCoverURL,
		FetchedAt: nowUTC(),
	}, nil
}

// signatureAndroidParams 计算酷狗 Android 签名。
// MD5(盐 + 排序后的key=value参数串 + body + 盐)。
// 对应 KuGouMusicApi util/helper.js 中的 signatureAndroidParams。
func signatureAndroidParams(params map[string]string, body, salt string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(params[k])
	}
	return md5Hash(salt + sb.String() + body + salt)
}

// signKey 计算请求密钥签名。
// MD5(hash + 盐 + appid + mid + userid)。
// 对应 KuGouMusicApi util/helper.js 中的 signKey。
func signKey(hashVal, mid, userid, appid, salt string) string {
	return md5Hash(hashVal + salt + appid + mid + userid)
}

// signParamsKey 计算登录接口的 key 参数。
// MD5(appid + 盐 + clientver + data)，对应 util/helper.js 的 signParamsKey。
func (k *Kugou) signParamsKey(data string) string {
	return md5Hash(k.appID() + k.salt() + k.clientVer() + data)
}

// sealFixed 用固定 key/iv 做 AES-CBC 加密，返回 hex。
// 对应 KuGouMusicApi util/crypto.js 的 cryptoAesEncrypt（带 opt.key/opt.iv）。
func sealFixed(plain, key, iv string) string {
	out, err := aesCBCEncrypt([]byte(plain), []byte(key), []byte(iv))
	if err != nil {
		return ""
	}
	return hex.EncodeToString(out)
}

// sealLogin 使用登录接口的加密方案（对应 util/crypto.js 的 cryptoAesEncrypt，无 opt.key 时）：
//
//	tempKey = 16 位随机小写字母数字
//	aesKey  = md5(tempKey) 的前 32 个十六进制字符（= 16 字节）
//	iv      = md5(tempKey)[16:32]
//	输出    = hex(ciphertext)
//
// 注意：设备注册用的是另一套方案（playlistAesEncrypt：6 位 key + base64 输出），两者不可混用。
func sealLogin(plain []byte) (sealed, error) {
	key := strings.ToLower(randomString(16))
	sum := md5Hash(key)
	// JS 用 CryptoJS.enc.Utf8.parse(key) 读取这串十六进制字符，
	// 因此密钥是 32 个 ASCII 字节（不是 hex 解码后的 16 字节），IV 同理取 16 个字符。
	aesKey := []byte(sum[:32])
	iv := []byte(sum[16:32])
	out, err := aesCBCEncrypt(plain, aesKey, iv)
	if err != nil {
		return sealed{}, err
	}
	return sealed{Key: key, Body: hex.EncodeToString(out)}, nil
}

// openLogin 解开登录接口的密文（对应 util/crypto.js 的 cryptoAesDecrypt）。
func openLogin(body, key string) ([]byte, error) {
	raw, err := hex.DecodeString(body)
	if err != nil {
		return nil, err
	}
	sum := md5Hash(key)
	return aesCBCDecrypt(raw, []byte(sum), []byte(sum[16:32]))
}

// LoginSession 登录会话信息。
type LoginSession struct {
	Token    string
	UserID   int64
	Nickname string
	Avatar   string
	VIPType  int
	VIPToken string
	Cookie   string // 可直接用于后续请求的 Cookie 字符串
}

// userVerify 获取风控验证令牌（对应 KuGouMusicApi module/user_verify.js）。
// 发送短信验证码前必须先调用它，否则会返回 error_code 20028 "请先通过验证"。
func (k *Kugou) userVerify() error {
	if k.auth != "" {
		return nil
	}

	now := fmt.Sprintf("%d", time.Now().Unix())
	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": now,
		"module_id":  "51",
	}

	signature := signatureAndroidParams(params, "", k.salt())
	params["signature"] = signature

	u, _ := url.Parse("http://gateway.kugou.com/v1/user_verify")
	q := u.Query()
	for key, val := range params {
		q.Set(key, val)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("x-router", "trackercdngz.kugou.com")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", now)
	req.Header.Set("mid", k.mid)
	// 带上设备身份 Cookie（KuGouMusicApi server.js 会自动注入这些）
	req.Header.Set("Cookie", k.deviceCookie())

	resp, err := k.http.Do(req)
	if err != nil {
		return fmt.Errorf("风控验证请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("读取风控验证响应失败: %w", err)
	}

	var result struct {
		Status int             `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("解析风控验证响应失败: %w (body: %s)", err, string(body))
	}
	var authData struct {
		Auth string `json:"auth"`
	}
	if err := json.Unmarshal(result.Data, &authData); err == nil && authData.Auth != "" {
		k.auth = authData.Auth
		return nil
	}
	return fmt.Errorf("风控验证未返回 auth 令牌 (status=%d body: %s)", result.Status, string(body))
}

// sendSMSCode 发送短信验证码。
// 对应 KuGouMusicApi module/captcha_sent.js。
// 流程：先调用 /v1/user_verify 获取 auth，再发送验证码。
func (k *Kugou) sendSMSCode(mobile string) error {
	if len(mobile) != 11 || mobile[0] != '1' {
		return errors.New("kugou: 无效的手机号")
	}

	// 确保有 dfid（登录前可能还未注册）
	if err := k.ensureDFID(); err != nil {
		return fmt.Errorf("设备注册失败: %w", err)
	}

	// 注意：不需要调用 /v1/user_verify —— 只要 DFID 来自真实设备注册，
	// 发送验证码即可通过风控检查（实测返回 status=1）。
	// 若服务端后续要求风控令牌，可启用下面这行：
	// if err := k.userVerify(); err != nil {
	// 	return fmt.Errorf("风控验证失败: %w", err)
	// }

	now := fmt.Sprintf("%d", time.Now().Unix())

	// 默认设备参数（KuGouMusicApi util/request.js 会自动注入这些）
	queryParams := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": now,
	}

	// 请求体只含三个字段（先构造，签名时需要包含 body）
	body := fmt.Sprintf(`{"businessid":5,"mobile":"%s","plat":3}`, mobile)

	// 签名对 query 参数 + body 计算（对应 JS: MD5(salt + paramsString + data + salt)）
	signature := signatureAndroidParams(queryParams, body, k.salt())
	queryParams["signature"] = signature

	u, _ := url.Parse("http://login.user.kugou.com/v7/send_mobile_code")
	q := u.Query()
	for key, val := range queryParams {
		q.Set(key, val)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodPost, u.String(), strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", now)
	req.Header.Set("mid", k.mid)
	// 带上设备身份 Cookie；风控令牌 auth 也放在里面（KuGouMusicApi 用 Set-Cookie 回传）
	cookie := k.deviceCookie()
	if k.auth != "" {
		cookie += "; auth=" + k.auth
	}
	req.Header.Set("Cookie", cookie)

	resp, err := k.http.Do(req)
	if err != nil {
		return fmt.Errorf("发送验证码请求失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("读取响应失败: %w", err)
	}

	var result struct {
		Status  int             `json:"status"`
		Message string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return fmt.Errorf("解析响应失败: %w (body: %s)", err, string(respBody))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" && len(result.Data) > 0 {
			var s string
			if json.Unmarshal(result.Data, &s) == nil {
				msg = s
			}
		}
		if msg == "" {
			msg = string(result.Data)
		}
		return fmt.Errorf("kugou: %s", msg)
	}
	return nil
}

// loginByCode 用手机号和验证码登录，返回会话信息。
// 对应 mygo-kgou LoginByCode。
func (k *Kugou) loginByCode(mobile, code string) (*LoginSession, error) {
	if len(mobile) != 11 || mobile[0] != '1' {
		return nil, errors.New("kugou: 无效的手机号")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("kugou: 验证码不能为空")
	}

	ms := time.Now().UnixMilli()

	// 登录参数用 cryptoAesEncrypt 方案：16 位 key，输出 hex
	innerData := fmt.Sprintf(`{"mobile":"%s","code":"%s"}`, mobile, code)
	sec, err := sealLogin([]byte(innerData))
	if err != nil {
		return nil, fmt.Errorf("加密登录参数失败: %w", err)
	}
	secBody := sec.Body

	// pk = cryptoRSAEncrypt({clienttime_ms, key})，大写 hex
	pkData := fmt.Sprintf(`{"clienttime_ms":%d,"key":"%s"}`, ms, sec.Key)
	pk, err := rsaSealRaw(k.rsaKey, []byte(pkData))
	if err != nil {
		return nil, fmt.Errorf("RSA 加密失败: %w", err)
	}

	// 构造完整请求体（对应 module/login_cellphone.js）
	// key = signParamsKey(clienttime_ms) = MD5(appid + salt + clientver + clienttime_ms)
	keySign := k.signParamsKey(fmt.Sprintf("%d", ms))
	masked := maskMobile(mobile)

	// JSON 字段顺序必须与 JS 的插入顺序一致，服务端按写入顺序解析。
	// 用结构体而不是 map（map 会按字母序输出）。
	t1Val := interface{}(0)
	t2Val := interface{}(0)
	var t3Val string
	var dfidVal, devVal, gitVerVal string

	if k.isLite {
		// 概念版：声明设备身份，并把当前时刻用固定密钥封两次
		dfidVal = k.dfid
		devVal = k.dev
		gitVerVal = "5f0b7c4"
		t1Val = sealFixed(fmt.Sprintf("|%d", ms), liteT1Key, liteT1IV)
		t2Val = sealFixed(
			fmt.Sprintf("%s|0f607264fc6318a92b9e13c65db7cd3c|%s|%s|%d", k.guid, k.mac, k.dev, ms),
			liteT2Key, liteT2IV)
	} else {
		t3Val = "MCwwLDAsMCwwLDAsMCwwLDA="
	}

	bodyMap := struct {
		Plat         int         `json:"plat"`
		SupportMulti int         `json:"support_multi"`
		T1           interface{} `json:"t1"`
		T2           interface{} `json:"t2"`
		ClienttimeMs int64       `json:"clienttime_ms"`
		Mobile       string      `json:"mobile"`
		Key          string      `json:"key"`
		PK           string      `json:"pk"`
		Params       string      `json:"params"`
		T3           string      `json:"t3,omitempty"`
		DFID         string      `json:"dfid,omitempty"`
		Dev          string      `json:"dev,omitempty"`
		GitVersion   string      `json:"gitversion,omitempty"`
	}{
		Plat:         1,
		SupportMulti: 1,
		T1:           t1Val,
		T2:           t2Val,
		ClienttimeMs: ms,
		Mobile:       masked,
		Key:          keySign,
		PK:           pk,
		Params:       secBody,
		T3:           t3Val,
		DFID:         dfidVal,
		Dev:          devVal,
		GitVersion:   gitVerVal,
	}

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, fmt.Errorf("构造登录请求体失败: %w", err)
	}
	body := string(bodyBytes)

	// 请求参数：与 MakcRe util/request.js 一致，签名覆盖的是「默认参数 + 请求体」，
	// 而不是请求体里的字段。
	clienttime := fmt.Sprintf("%d", time.Now().Unix())
	queryParams := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": clienttime,
	}
	queryParams["signature"] = signatureAndroidParams(queryParams, body, k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(queryParams))
	for key := range queryParams {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, queryParams[key])
	}
	endpoint := "https://loginserviceretry.kugou.com/v7/login_by_verifycode?" + query.Encode()

	if os.Getenv("KUGOU_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[login] secKey=%s\n", sec.Key)
		fmt.Fprintf(os.Stderr, "[login] params=%s\n", sec.Body)
		fmt.Fprintf(os.Stderr, "[login] pk=%s\n", pk)
		fmt.Fprintf(os.Stderr, "[login] key=%s\n", keySign)
		fmt.Fprintf(os.Stderr, "[login] body=%s\n", body)
		fmt.Fprintf(os.Stderr, "[login] url=%s\n", endpoint)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	// 登录服务只认手机客户端的 UA
	req.Header.Set("User-Agent", "Android16-1070-11440-130-0-LOGIN-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.kugou.com/")
	req.Header.Set("support-calm", "1")
	req.Header.Set("Cookie", k.deviceCookie())
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", clienttime)
	req.Header.Set("mid", k.mid)
	req.Header.Set("kg-rc", "1")
	req.Header.Set("kg-thash", "5d816a0")
	req.Header.Set("kg-rec", "1")
	req.Header.Set("kg-rf", "B9EDA08A64250DEFFBCADDEE00F8F25F")

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("登录请求失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取登录响应失败: %w", err)
	}

	// data 字段可能是对象（成功），也可能是字符串（失败时的错误描述）。
	var result struct {
		Status  int             `json:"status"`
		ErrCode int             `json:"error_code"`
		Error   string          `json:"error"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("解析登录响应失败: %w (body: %s)", err, string(respBody))
	}
	if result.Status != 1 {
		// 失败时 data 往往是错误文案
		var msg string
		if len(result.Data) > 0 {
			if err := json.Unmarshal(result.Data, &msg); err == nil && msg != "" {
				return nil, fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
			}
		}
		if result.Error != "" {
			return nil, fmt.Errorf("kugou: %s (code=%d)", result.Error, result.ErrCode)
		}
		return nil, fmt.Errorf("kugou: 登录被拒绝 (code=%d)", result.ErrCode)
	}

	var data struct {
		SecuParams string `json:"secu_params"`
		Token      string `json:"token"`
		UserID     int64  `json:"userid"`
		Nickname   string `json:"nickname"`
		Pic        string `json:"user_pic"`
		VIPType    int    `json:"vip_type"`
		VIPToken   string `json:"vip_token"`
	}
	if err := json.Unmarshal(result.Data, &data); err != nil {
		return nil, fmt.Errorf("解析登录数据失败: %w (body: %s)", err, string(respBody))
	}

	session := &LoginSession{
		Token:    data.Token,
		UserID:   data.UserID,
		Nickname: data.Nickname,
		Avatar:   data.Pic,
		VIPType:  data.VIPType,
		VIPToken: data.VIPToken,
	}

	// secu_params 里可能有真正的 token（用本次的 key 解开）
	if data.SecuParams != "" {
		if plain, err := openLogin(data.SecuParams, sec.Key); err == nil {
			var obj map[string]interface{}
			if json.Unmarshal(plain, &obj) == nil {
				if v, ok := obj["token"].(string); ok && v != "" {
					session.Token = v
				}
				if v, ok := obj["userid"].(float64); ok && v != 0 {
					session.UserID = int64(v)
				}
			} else {
				text := strings.Trim(strings.TrimSpace(string(plain)), `"`)
				if text != "" && !strings.ContainsAny(text, "{}\n") {
					session.Token = text
				}
			}
		}
	}

	cookieParts := []string{
		fmt.Sprintf("kgmid=%d", data.UserID),
		fmt.Sprintf("token=%s", data.Token),
	}
	session.Cookie = strings.Join(cookieParts, "; ")

	return session, nil
}

// ---------------------------------------------------------------------------
// 二维码登录
//
// 对应 MakcRe/KuGouMusicApi 的 module/login_qr_key.js 与 login_qr_check.js，
// 以及 util/request.js 里的 web 签名算法：
//
//	signature = MD5(webSalt + sorted("k=v" 拼接) + data + webSalt)
//
// 注意：MakcRe 是把 "k=v" 拼成字符串后整体排序（不是按 key 排序），
// 这里保持完全一致，否则服务端会返回 error_code=20010。
// ---------------------------------------------------------------------------

const kugouStdAppID = "1005"

// login_by_token 的概念版固定 AES key/iv（见 MakcRe module/login_token.js）
const (
	kugouLiteTokenKey = "c24f74ca2820225badc01946dba4fdf7"
	kugouLiteTokenIV  = "adc01946dba4fdf7"
)

// /v5/url 的固定参数（见 MakcRe module/song_url.js）。
//
// 注意：/v5/url 与 /tracker/v5/url 两个端点**始终使用 Lite 那组参数**
// （kugouPageIDLite / kugouPPageIDLite / kugouPIDLite），无论是标准版还是
// 概念版客户端——这与 KuGouMusicApi 源码一致，是有意为之，不要误改成按
// isLite 切换。
const (
	kugouPageIDLite  = "967177915"
	kugouPPageIDLite = "356753938,823673182,967485191"
	kugouPIDLite     = "411"
)
const kugouWebSalt = "NVPh5oo715z5DIWAeQlhMDsWXXQV4hwt"
const kugouSrcAppID = "2919"

// QRCodeStatus 表示酷狗二维码当前状态。
type QRCodeStatus struct {
	// Code: 0=已过期 1=等待扫码 2=已扫码待确认 4=授权成功
	Code int
	// Token / UserID 在 Code==4 时有效。
	Token  string
	UserID int64
}

// signatureWebParams 计算 web 版接口的 signature。
// params 中不应包含 signature 本身。
func signatureWebParams(params map[string]string) string {
	parts := make([]string, 0, len(params))
	for k, v := range params {
		parts = append(parts, k+"="+v)
	}
	// 与 JS 一致：按 "k=v" 整体排序
	sort.Strings(parts)
	return md5Hash(kugouWebSalt + strings.Join(parts, "") + kugouWebSalt)
}

// webDefaultParams 构造 web 接口的默认参数。
func (k *Kugou) webDefaultParams() map[string]string {
	return map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
	}
}

// getWeb 执行一个带 web 签名的 GET 请求。
func (k *Kugou) getWeb(endpoint string, extra map[string]string) ([]byte, error) {
	params := k.webDefaultParams()
	for key, val := range extra {
		params[key] = val
	}
	params["signature"] = signatureWebParams(params)

	query := url.Values{}
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		query.Set(key, params[key])
	}

	fullURL := "https://login-user.kugou.com" + endpoint + "?" + query.Encode()
	req, err := http.NewRequest(http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", params["clienttime"])
	req.Header.Set("mid", k.mid)
	req.Header.Set("kg-rc", "1")
	req.Header.Set("kg-thash", "5d816a0")
	req.Header.Set("kg-rec", "1")
	req.Header.Set("kg-rf", "B9EDA08A64250DEFFBCADDEE00F8F25F")
	req.Header.Set("Cookie", k.deviceCookie())

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", endpoint, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 响应失败: %w", endpoint, err)
	}
	return body, nil
}

// RequestQRCode 向酷狗申请一个新的登录二维码。
func (k *Kugou) RequestQRCode() (*QRCodeInfo, error) {
	if err := k.ensureDFID(); err != nil {
		return nil, fmt.Errorf("设备注册失败: %w", err)
	}

	// appid 必须与平台一致：概念版用 3116，标准版用 1005。
	// 用错会导致后续接口报 error_code 20018（token api error）。
	// 参考 MakcRe module/login_qr_authorize.js 的说明。
	extra := map[string]string{
		"appid":      k.appID(),
		"type":       "1",
		"plat":       "4",
		"qrcode_txt": "https://h5.kugou.com/apps/loginQRCode/html/index.html?appid=" + k.appID() + "&",
		"srcappid":   kugouSrcAppID,
	}

	body, err := k.getWeb("/v2/qrcode", extra)
	if err != nil {
		return nil, err
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Error   string `json:"error"`
		Data    struct {
			QRCode    string `json:"qrcode"`
			QRCodeImg string `json:"qrcode_img"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析二维码响应失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 1 || result.Data.QRCode == "" {
		if result.Error != "" {
			return nil, fmt.Errorf("kugou: %s", result.Error)
		}
		return nil, fmt.Errorf("kugou: 获取二维码失败 (code=%d)", result.ErrCode)
	}

	return &QRCodeInfo{
		Key:         result.Data.QRCode,
		URL:         "https://h5.kugou.com/apps/loginQRCode/html/index.html?qrcode=" + result.Data.QRCode,
		Content:     "https://h5.kugou.com/apps/loginQRCode/html/index.html?qrcode=" + result.Data.QRCode,
		ImageBase64: result.Data.QRCodeImg,
	}, nil
}

// CheckQRCode 查询二维码状态。
func (k *Kugou) CheckQRCode(key string) (*QRCodeStatus, error) {
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("kugou: 二维码 key 为空")
	}

	extra := map[string]string{
		"plat":     "4",
		"appid":    k.appID(),
		"srcappid": kugouSrcAppID,
		"qrcode":   key,
		"dev":      k.dev,
	}

	body, err := k.getWeb("/v2/get_userinfo_qrcode", extra)
	if err != nil {
		return nil, err
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Error   string `json:"error"`
		Data    struct {
			Status int             `json:"status"`
			Token  string          `json:"token"`
			UserID json.RawMessage `json:"userid"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析二维码状态失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 1 {
		if result.Error != "" {
			return nil, fmt.Errorf("kugou: %s", result.Error)
		}
		return nil, fmt.Errorf("kugou: 查询二维码状态失败 (code=%d)", result.ErrCode)
	}

	// userid 可能是数字或字符串，两种都要能解析。
	var userID int64
	if len(result.Data.UserID) > 0 {
		var num int64
		if err := json.Unmarshal(result.Data.UserID, &num); err == nil {
			userID = num
		} else {
			var str string
			if err := json.Unmarshal(result.Data.UserID, &str); err == nil {
				fmt.Sscanf(str, "%d", &userID)
			}
		}
	}

	return &QRCodeStatus{
		Code:   result.Data.Status,
		Token:  result.Data.Token,
		UserID: userID,
	}, nil
}

// LoginWithQRCode 生成二维码并轮询登录状态，成功后返回 Cookie。
// qrWriter 可选：用于把二维码图片写出去（传 nil 则终端渲染）。
// terminal=true 时在标准输出渲染终端二维码（配合 nil 的 qrWriter）。
func (k *Kugou) LoginWithQRCode(qrWriter io.Writer, timeout time.Duration) (string, error) {
	return k.loginQR(qrWriter, timeout, true)
}

// LoginWithQRCodeOpts 允许关闭终端渲染（只写文件）。
func (k *Kugou) LoginWithQRCodeOpts(qrWriter io.Writer, timeout time.Duration, terminal bool) (string, error) {
	return k.loginQR(qrWriter, timeout, terminal)
}

func (k *Kugou) loginQR(qrWriter io.Writer, timeout time.Duration, terminal bool) (string, error) {
	info, err := k.RequestQRCode()
	if err != nil {
		return "", err
	}

	if qrWriter != nil && info.ImageBase64 != "" {
		payload := strings.TrimPrefix(info.ImageBase64, "data:image/png;base64,")
		raw, decErr := base64.StdEncoding.DecodeString(payload)
		if decErr == nil {
			qrWriter.Write(raw)
		}
	}

	if terminal && qrWriter == nil {
		fmt.Println("请使用酷狗 App 扫码登录：")
		fmt.Println(RenderQR(*info))
		fmt.Println(info.URL)
	} else {
		fmt.Printf("请使用酷狗 App 扫码登录：\n%s\n", info.URL)
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := k.CheckQRCode(info.Key)
		if err != nil {
			return "", err
		}
		switch status.Code {
		case 0:
			return "", errors.New("kugou: 二维码已过期，请重试")
		case 1:
			// 等待扫码
		case 2:
			fmt.Println("已扫码，等待确认...")
		case 4:
			if status.Token == "" {
				return "", errors.New("kugou: 登录成功但未返回 token")
			}
			// QR 登录返回的 token 需要再走一次 login_by_token 刷新，
			// 换到带 t1 的完整会话，否则后续接口会报 token api error(20018)。
			session := &LoginSession{
				Token:  status.Token,
				UserID: status.UserID,
			}
			session.Cookie = strings.Join([]string{
				fmt.Sprintf("token=%s", status.Token),
				fmt.Sprintf("userid=%d", status.UserID),
			}, "; ")
			_ = session

			oldCookie := k.cookie
			k.cookie = session.Cookie
			refreshed, err := k.RefreshToken()
			k.cookie = oldCookie
			if err != nil {
				if os.Getenv("KUGOU_DEBUG") != "" {
					fmt.Fprintf(os.Stderr, "[qr] token 刷新失败，沿用原始 token: %v\n", err)
				}
				return session.Cookie, nil
			}
			return refreshed, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", errors.New("kugou: 二维码登录超时")
}

// maskMobile 掩码手机号。
func maskMobile(mobile string) string {
	if len(mobile) != 11 {
		return mobile
	}
	return mobile[:2] + "*****" + mobile[10:]
}

// LoginWithCode 用手机号和已收到的验证码完成登录（非交互模式）。
// 验证码必须先通过 sendSMSCode 发送到该手机号。
func (k *Kugou) LoginWithCode(mobile, code string) (string, error) {
	if err := k.ensureDFID(); err != nil {
		return "", fmt.Errorf("设备注册失败: %w", err)
	}
	session, err := k.loginByCode(mobile, code)
	if err != nil {
		return "", fmt.Errorf("登录失败: %w", err)
	}
	fmt.Printf("登录成功！用户：%s (ID: %d)\n", session.Nickname, session.UserID)
	if session.VIPType > 0 {
		fmt.Printf("VIP 等级：%d\n", session.VIPType)
	}
	return session.Cookie, nil
}

// SendSMSCode 对外暴露发送验证码（供非交互流程分两步使用）。
func (k *Kugou) SendSMSCode(mobile string) error {
	return k.sendSMSCode(mobile)
}

// LoginKugou 执行完整的酷狗登录流程：发送验证码 -> 用户输入验证码 -> 登录获取 Cookie。
func (k *Kugou) LoginKugou() (string, error) {
	fmt.Print("请输入手机号: ")
	var mobile string
	fmt.Scanln(&mobile)
	mobile = strings.TrimSpace(mobile)

	if err := k.sendSMSCode(mobile); err != nil {
		return "", fmt.Errorf("发送验证码失败: %w", err)
	}
	fmt.Println("验证码已发送，请查收短信。")

	fmt.Print("请输入验证码: ")
	var code string
	fmt.Scanln(&code)
	code = strings.TrimSpace(code)

	session, err := k.loginByCode(mobile, code)
	if err != nil {
		return "", fmt.Errorf("登录失败: %w", err)
	}

	fmt.Printf("登录成功！用户：%s (ID: %d)\n", session.Nickname, session.UserID)
	if session.VIPType > 0 {
		fmt.Printf("VIP 等级：%d\n", session.VIPType)
	}

	return session.Cookie, nil
}

var _ Service = (*Kugou)(nil)

var _ = fmt.Sprintf

var _ = time.Second

var _ = io.Copy

// RefreshTokenWith 用指定的 Cookie 刷新登录态（测试辅助）。
func (k *Kugou) RefreshTokenWith(cookie string) (string, error) {
	old := k.cookie
	k.cookie = cookie
	defer func() { k.cookie = old }()
	return k.RefreshToken()
}
