-- Older versions stored URL parse errors, which could include notification secrets.
UPDATE notify_channels
SET last_error = 'invalid notification address or Telegram bot token'
WHERE kind <> 'email' AND substr(last_error, 1, 7) = 'parse "';

-- Preserve the title of previous channel-down notices and redact their details.
UPDATE notifications
SET body = CASE
    WHEN instr(body, char(10) || 'parse "') > 0
      THEN substr(body, 1, instr(body, char(10) || 'parse "')) || 'invalid notification address or Telegram bot token'
    ELSE body
  END,
  msg_params = CASE
    WHEN json_valid(msg_params) THEN
      CASE WHEN json_type(msg_params) = 'object'
        AND substr(COALESCE(json_extract(msg_params, '$.detail'), ''), 1, 7) = 'parse "'
      THEN json_set(msg_params, '$.detail', 'invalid notification address or Telegram bot token')
      ELSE msg_params END
    ELSE msg_params
  END
WHERE event = 'channel_down';
