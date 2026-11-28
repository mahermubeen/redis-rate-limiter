-- Token bucket, atomically.
-- KEYS[1]  hash with fields t (tokens, may be fractional) and ts (last update ms)
-- ARGV[1]  capacity, ARGV[2] ms to refill a full bucket, ARGV[3] cost
-- Returns  {allowed 0|1, remaining, retry_after_ms, reset_after_ms}
--
-- Allows bursts up to capacity, then a steady rate of capacity per window.
local cap    = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local cost   = tonumber(ARGV[3])
local rate   = cap / window -- tokens per ms

local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local h = redis.call('HMGET', KEYS[1], 't', 'ts')
local tokens = tonumber(h[1])
local ts     = tonumber(h[2])
if tokens == nil or ts == nil then
  tokens = cap
  ts = now
end
if now > ts then
  tokens = math.min(cap, tokens + (now - ts) * rate)
  ts = now
end -- if the clock went backwards, don't refill and keep the later timestamp

local allowed, retry = 0, 0
if tokens >= cost then
  tokens = tokens - cost
  allowed = 1
else
  retry = math.ceil((cost - tokens) / rate)
  if retry < 1 then retry = 1 end
end

local reset = math.ceil((cap - tokens) / rate)
redis.call('HSET', KEYS[1], 't', tokens, 'ts', ts)
redis.call('PEXPIRE', KEYS[1], reset + 1000)
return {allowed, math.floor(tokens), retry, reset}
