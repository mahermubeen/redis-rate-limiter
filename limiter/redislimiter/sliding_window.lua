-- Sliding window counter, atomically: read, decide, write.
-- KEYS[1]  hash with fields s (current window start ms), c (count in current
--          window), p (count in previous window)
-- ARGV[1]  limit, ARGV[2] window in ms, ARGV[3] cost of this request
-- Returns  {allowed 0|1, remaining, retry_after_ms, reset_after_ms}
--
-- Estimate = previous_count * (portion of previous window still inside the
-- sliding window) + current_count. O(1) memory per key, and close to an exact
-- sliding log. Time comes from Redis, so app servers' clocks don't matter.
local limit  = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local cost   = tonumber(ARGV[3])

local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local cur_start = now - (now % window)
local elapsed = now - cur_start
local reset = window - elapsed

local h = redis.call('HMGET', KEYS[1], 's', 'c', 'p')
local s    = tonumber(h[1])
local cur  = tonumber(h[2]) or 0
local prev = tonumber(h[3]) or 0
if s ~= cur_start then
  -- the stored window is old: it becomes "previous" if adjacent, else nothing
  if s == cur_start - window then prev = cur else prev = 0 end
  cur = 0
end

local used = prev * ((window - elapsed) / window) + cur

if used + cost > limit then
  local retry = reset
  local room = limit - cur - cost
  if prev > 0 and room >= 0 then
    -- wait until the previous window's weighted share has shrunk enough
    retry = math.ceil(window * (1 - room / prev)) - elapsed
  end
  if retry < 1 then retry = 1 end
  return {0, math.max(0, math.floor(limit - used)), retry, reset}
end

cur = cur + cost
redis.call('HSET', KEYS[1], 's', cur_start, 'c', cur, 'p', prev)
redis.call('PEXPIRE', KEYS[1], window * 2)
return {1, math.max(0, math.floor(limit - used - cost)), 0, reset}
