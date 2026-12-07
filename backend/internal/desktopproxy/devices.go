package desktopproxy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	maxDevices = 3
	deviceTTL  = 90 * 24 * time.Hour
	setupTTL   = 10 * time.Minute
)

var errDeviceLimit = errors.New("desktop proxy device limit reached")

type device struct {
	ID        string `json:"id"`
	KeyID     int64  `json:"key_id"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
}

type deviceStore struct{ redis *redis.Client }

type setupGrant struct {
	UserID int64 `json:"user_id"`
	KeyID  int64 `json:"key_id"`
}

const setupKeyPrefix = "desktop_proxy:setup:"

var errSetupRate = errors.New("too many desktop proxy setup codes")

var issueSetup = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return -1 end
local issued = tonumber(redis.call('GET', KEYS[2]) or '0')
if issued >= 5 then return 0 end
if redis.call('SET', KEYS[3], ARGV[1], 'EX', ARGV[2], 'NX') == false then return 2 end
if redis.call('INCR', KEYS[2]) == 1 then redis.call('EXPIRE', KEYS[2], 60) end
return 1
`)

func (s deviceStore) issueSetup(ctx context.Context, userID, keyID int64) (string, error) {
	code, err := randomToken()
	if err != nil {
		return "", err
	}
	id, _ := tokenID(code)
	data, err := json.Marshal(setupGrant{UserID: userID, KeyID: keyID})
	if err != nil {
		return "", err
	}
	limit := "desktop_proxy:setup_rate:" + strconv.FormatInt(userID, 10)
	result, err := issueSetup.Run(ctx, s.redis, []string{blockedKey(userID), limit, setupKeyPrefix + id}, data, int(setupTTL.Seconds())).Int()
	if err != nil {
		return "", err
	}
	switch result {
	case 1:
		return code, nil
	case -1:
		return "", errBlocked
	case 0:
		return "", errSetupRate
	default:
		return "", errors.New("could not create a unique desktop proxy setup code")
	}
}

func (s deviceStore) takeSetup(ctx context.Context, code string) (setupGrant, error) {
	var grant setupGrant
	id, ok := tokenID(code)
	if !ok {
		return grant, redis.Nil
	}
	data, err := s.redis.GetDel(ctx, setupKeyPrefix+id).Bytes()
	if err != nil {
		return grant, err
	}
	err = json.Unmarshal(data, &grant)
	return grant, err
}

func randomToken() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

func deviceKey(userID int64) string  { return "desktop_proxy:devices:" + strconv.FormatInt(userID, 10) }
func blockedKey(userID int64) string { return "desktop_proxy:blocked:" + strconv.FormatInt(userID, 10) }

// All edits for one user are serialized in Redis across application instances.
var registerDevice = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then return -1 end
local records = redis.call('HGETALL', KEYS[1])
for i = 1, #records, 2 do
    if cjson.decode(records[i+1]).expires_at <= tonumber(ARGV[3]) then
        redis.call('HDEL', KEYS[1], records[i])
    end
end
if redis.call('HLEN', KEYS[1]) >= tonumber(ARGV[4]) then return 0 end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
redis.call('EXPIRE', KEYS[1], ARGV[5])
return 1
`)

var errBlocked = errors.New("desktop proxy is disabled for this user")

func (s deviceStore) enroll(ctx context.Context, userID, keyID int64) (device, string, error) {
	token, err := randomToken()
	if err != nil {
		return device{}, "", err
	}
	id, _ := tokenID(token)
	now := time.Now()
	d := device{ID: id, KeyID: keyID, CreatedAt: now.Unix(), ExpiresAt: now.Add(deviceTTL).Unix()}
	data, err := json.Marshal(d)
	if err != nil {
		return device{}, "", err
	}
	result, err := registerDevice.Run(ctx, s.redis, []string{deviceKey(userID), blockedKey(userID)}, id, data, now.Unix(), maxDevices, int(deviceTTL.Seconds())).Int()
	if err != nil {
		return device{}, "", err
	}
	switch result {
	case -1:
		return device{}, "", errBlocked
	case 0:
		return device{}, "", errDeviceLimit
	}
	return d, token, nil
}

func tokenID(token string) (string, bool) {
	if len(token) != 43 {
		return "", false
	}
	bytes, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(bytes) != 32 {
		return "", false
	}
	sum := sha256.Sum256(bytes)
	return hex.EncodeToString(sum[:]), true
}

func (s deviceStore) get(ctx context.Context, userID int64, id string) (device, error) {
	var d device
	pipe := s.redis.Pipeline()
	blocked := pipe.Exists(ctx, blockedKey(userID))
	entry := pipe.HGet(ctx, deviceKey(userID), id)
	if _, err := pipe.Exec(ctx); err != nil {
		return d, err
	}
	if blocked.Val() != 0 {
		return d, errBlocked
	}
	if err := json.Unmarshal([]byte(entry.Val()), &d); err != nil {
		return d, err
	}
	if d.ExpiresAt <= time.Now().Unix() {
		return d, redis.Nil
	}
	return d, nil
}

func (s deviceStore) list(ctx context.Context, userID int64) ([]device, error) {
	entries, err := s.redis.HVals(ctx, deviceKey(userID)).Result()
	if err != nil {
		return nil, err
	}
	out := make([]device, 0, len(entries))
	for _, value := range entries {
		var d device
		if err := json.Unmarshal([]byte(value), &d); err != nil {
			return nil, err
		}
		if d.ExpiresAt > time.Now().Unix() {
			out = append(out, d)
		}
	}
	return out, nil
}

var chargeTunnel = redis.NewScript(`
if redis.call('EXISTS', KEYS[3]) == 1 then return -1 end
local payload = redis.call('HGET', KEYS[4], ARGV[1])
if not payload then return -1 end
local record = cjson.decode(payload)
local now = tonumber(ARGV[2])
if record.expires_at <= now then return -1 end
local minute = tonumber(redis.call('GET', KEYS[1]) or '0')
local day = tonumber(redis.call('GET', KEYS[2]) or '0')
if minute >= 20 or day >= 128 then return 0 end
if redis.call('INCR', KEYS[1]) == 1 then redis.call('EXPIRE', KEYS[1], 120) end
if redis.call('INCR', KEYS[2]) == 1 then redis.call('EXPIRE', KEYS[2], 172800) end
local ttl = tonumber(ARGV[3])
if record.expires_at < now + ttl - 86400 then
    record.expires_at = now + ttl
    redis.call('HSET', KEYS[4], ARGV[1], cjson.encode(record))
    redis.call('EXPIRE', KEYS[4], ttl)
end
return 1
`)

func (s deviceStore) charge(ctx context.Context, userID int64, id string) (int, error) {
	now := time.Now().Unix()
	prefix := "desktop_proxy:limit:" + strconv.FormatInt(userID, 10)
	minute := prefix + ":m:" + strconv.FormatInt(now/60, 10)
	day := prefix + ":d:" + strconv.FormatInt(now/86400, 10)
	return chargeTunnel.Run(ctx, s.redis, []string{minute, day, blockedKey(userID), deviceKey(userID)}, id, now, int(deviceTTL.Seconds())).Int()
}
