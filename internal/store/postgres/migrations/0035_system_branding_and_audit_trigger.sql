-- Split outbound_proxy trigger on system_settings so non-proxy keys (e.g. branding)
-- do not trigger system_proxy policy invalidation notifications.
DROP TRIGGER IF EXISTS outbound_proxy_policy ON system_settings;

DROP TRIGGER IF EXISTS outbound_proxy_policy_upsert ON system_settings;
CREATE TRIGGER outbound_proxy_policy_upsert
AFTER INSERT OR UPDATE ON system_settings
FOR EACH ROW
WHEN (NEW.key = 'outbound_proxy')
EXECUTE FUNCTION arka_policy_changed('system_proxy');

DROP TRIGGER IF EXISTS outbound_proxy_policy_delete ON system_settings;
CREATE TRIGGER outbound_proxy_policy_delete
AFTER DELETE ON system_settings
FOR EACH ROW
WHEN (OLD.key = 'outbound_proxy')
EXECUTE FUNCTION arka_policy_changed('system_proxy');
