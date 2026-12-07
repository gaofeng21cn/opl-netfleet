include $(TOPDIR)/rules.mk

PKG_NAME:=opl-netfleet
PKG_VERSION:=0.9.75
PKG_RELEASE:=
PKG_LICENSE:=GPL-3.0-only
PKG_MAINTAINER:=OPL NetFleet

RSTRIP:=:
STRIP:=:

include $(INCLUDE_DIR)/package.mk

define Package/opl-netfleet
  $(if $(NETFLEET_PKG_ARCH),PKGARCH:=$(NETFLEET_PKG_ARCH))
  SECTION:=net
  CATEGORY:=Network
  TITLE:=OPL NetFleet control daemon and OpenWrt runtime
  REPLACES:=opl-netfleet-kernel opl-netfleet-plugin-activation opl-netfleet-plugin-compilation opl-netfleet-plugin-components opl-netfleet-plugin-configuration opl-netfleet-plugin-dashboard opl-netfleet-plugin-events opl-netfleet-plugin-maintenance opl-netfleet-plugin-mihomo opl-netfleet-plugin-models opl-netfleet-plugin-network opl-netfleet-plugin-platform opl-netfleet-plugin-platform-openwrt opl-netfleet-plugin-platform-storage opl-netfleet-plugin-product-ui opl-netfleet-plugin-recovery opl-netfleet-plugin-refresh opl-netfleet-plugin-scheduler opl-netfleet-plugin-selection opl-netfleet-plugin-selection-algorithm opl-netfleet-plugin-setup opl-netfleet-plugin-site-sync opl-netfleet-plugin-status opl-netfleet-plugin-subscriptions
  DEPENDS:=+ucode +ucode-mod-fs +ucode-mod-uci +ucode-mod-ubus +curl +ca-bundle +ip-full +nftables-json +kmod-nft-socket +kmod-nft-tproxy
endef

define Package/opl-netfleet/description
  OPL NetFleet static Go control-plane daemon (netfleetd) and thin OpenWrt
  TProxy/nftables gateway adapter for declarative multi-egress policy routing.
endef

define Build/Compile
endef

define Package/opl-netfleet/install
	$(INSTALL_DIR) $(1)/etc/init.d $(1)/etc/opl-netfleet/policy-sources $(1)/etc/opl-netfleet/extensions
	$(INSTALL_BIN) ./files/etc/init.d/opl-netfleet $(1)/etc/init.d/opl-netfleet
	$(INSTALL_BIN) ./files/etc/init.d/opl-netfleet-core $(1)/etc/init.d/opl-netfleet-core
	$(INSTALL_DATA) ./files/etc/opl-netfleet/policy.example.json $(1)/etc/opl-netfleet/policy.example.json
	$(INSTALL_DATA) ./files/etc/opl-netfleet/probes.v1.json $(1)/etc/opl-netfleet/probes.v1.json
	$(INSTALL_DATA) ./files/etc/opl-netfleet/direct-cdn.v1.json $(1)/etc/opl-netfleet/direct-cdn.v1.json
	$(INSTALL_DATA) ./files/etc/opl-netfleet/rulesets.lock.json $(1)/etc/opl-netfleet/rulesets.lock.json
	$(INSTALL_DATA) ./files/etc/opl-netfleet/policy-sources/base-v2.json $(1)/etc/opl-netfleet/policy-sources/base-v2.json

	$(INSTALL_DIR) $(1)/usr/bin $(1)/usr/libexec/rpcd
	$(INSTALL_BIN) ./netfleetd-bin $(1)/usr/bin/netfleetd
	$(INSTALL_BIN) ./files/usr/libexec/rpcd/opl-netfleet $(1)/usr/libexec/rpcd/opl-netfleet

	$(INSTALL_DIR) $(1)/usr/share/opl-netfleet/nikki
	$(INSTALL_DATA) ./files/usr/share/opl-netfleet/build.json $(1)/usr/share/opl-netfleet/build.json
	$(INSTALL_DATA) ./files/etc/config/netfleet $(1)/usr/share/opl-netfleet/netfleet.config
	$(INSTALL_DATA) ./LICENSE $(1)/usr/share/opl-netfleet/LICENSE.Apache-2.0
	$(CP) ./files/usr/share/opl-netfleet/nikki/. $(1)/usr/share/opl-netfleet/nikki/
endef

define Package/opl-netfleet/preinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
upgrade_state=/tmp/opl-netfleet-package-upgrade-state
stop_netfleet() {
	if [ -x /etc/init.d/opl-netfleet ] && /etc/init.d/opl-netfleet running >/dev/null 2>&1; then
		/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || return 1
	elif [ -x /etc/init.d/opl-netfleet ]; then
		/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || true
	fi
}
stop_core() {
	[ -x /etc/init.d/opl-netfleet-core ] || return 0
	/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || return 1
}
hash_core_runtime() {
	out=$$( (
		if command -v sha256sum >/dev/null 2>&1; then
			sha256sum /etc/init.d/opl-netfleet-core /usr/libexec/mihomo 2>/dev/null || true
		elif command -v shasum >/dev/null 2>&1; then
			shasum -a 256 /etc/init.d/opl-netfleet-core /usr/libexec/mihomo 2>/dev/null || true
		fi
	) | awk '{printf "%s;", $$1}')
	printf '%s\n' "$${out:-none}"
}
is_upgrade=0
[ "$${PKG_UPGRADE:-0}" != 1 ] || is_upgrade=1
[ "$${1:-}" != upgrade ] || is_upgrade=1
[ "$$is_upgrade" = 1 ] || exit 0
[ ! -e "$$upgrade_state" ] || {
	printf '%s\n' 'opl-netfleet: previous package state restoration is incomplete' >&2
	exit 1
}
backend=native-mihomo
if [ -e /etc/opl-netfleet/backend.json ]; then
	backend=$$(jsonfilter -i /etc/opl-netfleet/backend.json -e '@.kind' 2>/dev/null || echo native-mihomo)
fi
case "$$backend" in nikki-mihomo|native-mihomo) ;; *) backend=native-mihomo ;; esac
enabled=0; running=0; core_enabled=0; core_running=0
if [ -x /etc/init.d/opl-netfleet ]; then
	/etc/init.d/opl-netfleet enabled >/dev/null 2>&1 && enabled=1 || true
	/etc/init.d/opl-netfleet running >/dev/null 2>&1 && running=1 || true
fi
if [ "$$backend" = native-mihomo ] && [ -x /etc/init.d/opl-netfleet-core ]; then
	/etc/init.d/opl-netfleet-core enabled >/dev/null 2>&1 && core_enabled=1 || true
	/etc/init.d/opl-netfleet-core running >/dev/null 2>&1 && core_running=1 || true
fi
core_preserved=0
old_core_sha=$$(hash_core_runtime)
if [ "$$backend" = native-mihomo ] && [ "$$core_running" = 1 ] && [ "$${NETFLEET_UPGRADE_STOP_CORE:-0}" != 1 ] && [ -x /usr/bin/netfleetd ]; then
	core_status=$$(/usr/bin/netfleetd gateway status 2>/dev/null || true)
	core_run=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.core_running' 2>/dev/null || true)
	core_ready=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.ready' 2>/dev/null || true)
	if [ "$$core_run" = true ] && [ "$$core_ready" = true ]; then
		core_preserved=1
	fi
fi
umask 077
printf '%s %s %s %s %s %s %s\n' "$$backend" "$$enabled" "$$running" "$$core_enabled" "$$core_running" "$$core_preserved" "$$old_core_sha" >"$$upgrade_state" || exit 1
stop_netfleet || exit 1
if [ "$$backend" = native-mihomo ] && [ "$$core_preserved" != 1 ]; then
	stop_core || exit 1
	if [ -x /usr/bin/netfleetd ]; then
		core_run=""; core_clean=""
		for _ in 1 2 3 4 5; do
			core_status=$$(/usr/bin/netfleetd gateway status 2>/dev/null || true)
			core_run=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.core_running' 2>/dev/null || true)
			core_clean=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.clean' 2>/dev/null || true)
			[ "$$core_run" != true ] && [ "$$core_clean" != false ] && break
			[ "$$core_run" != true ] && break
			sleep 1
		done
		if [ "$$core_run" = true ] || [ "$$core_clean" = false ]; then
			printf '%s\n' 'opl-netfleet: dataplane cleanup unconfirmed; refusing upgrade' >&2
			exit 1
		fi
	fi
fi
for legacy_path in /usr/share/opl-netfleet/nikki /usr/share/opl-netfleet/system.json /usr/share/opl-netfleet/plugins /usr/bin/netfleetd; do
	[ ! -L "$$legacy_path" ] || rm -f "$$legacy_path"
done
exit 0
endef

define Package/opl-netfleet/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
hash_core_runtime() {
	out=$$( (
		if command -v sha256sum >/dev/null 2>&1; then
			sha256sum /etc/init.d/opl-netfleet-core /usr/libexec/mihomo 2>/dev/null || true
		elif command -v shasum >/dev/null 2>&1; then
			shasum -a 256 /etc/init.d/opl-netfleet-core /usr/libexec/mihomo 2>/dev/null || true
		fi
	) | awk '{printf "%s;", $$1}')
	printf '%s\n' "$${out:-none}"
}
for path in \
	/etc/opl-netfleet/policy.example.json \
	/etc/opl-netfleet/probes.v1.json \
	/etc/opl-netfleet/direct-cdn.v1.json \
	/etc/opl-netfleet/policy-sources/base-v2.json \
	/etc/opl-netfleet/rulesets.lock.json; do
	[ ! -f "$$path.apk-new" ] || mv -f "$$path.apk-new" "$$path" || exit 1
done
mkdir -p /etc/opl-netfleet/native/profiles /etc/opl-netfleet/native/subscriptions
chmod 0700 /etc/opl-netfleet /etc/opl-netfleet/native /etc/opl-netfleet/native/profiles /etc/opl-netfleet/native/subscriptions
if [ ! -f /etc/config/netfleet ] && [ -f /usr/share/opl-netfleet/netfleet.config ]; then
	cp /usr/share/opl-netfleet/netfleet.config /etc/config/netfleet || exit 1
	chmod 0600 /etc/config/netfleet || exit 1
fi
if [ ! -f /etc/opl-netfleet/backend.json ]; then
	if [ -e /etc/init.d/nikki ]; then
		printf '{"kind":"nikki-mihomo"}\n' >/etc/opl-netfleet/backend.json
	else
		printf '{"kind":"native-mihomo"}\n' >/etc/opl-netfleet/backend.json
	fi
	chmod 0600 /etc/opl-netfleet/backend.json
fi
rm -f /usr/share/opl-netfleet/current /usr/share/opl-netfleet/previous /usr/share/opl-netfleet/shell.json

upgrade_state=/tmp/opl-netfleet-package-upgrade-state
is_upgrade=0
[ "$${PKG_UPGRADE:-0}" != 1 ] || is_upgrade=1
[ ! -s "$$upgrade_state" ] || is_upgrade=1
if [ "$$is_upgrade" != 1 ]; then
	/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet-core disable >/dev/null 2>&1 || true
	/etc/init.d/opl-netfleet enable >/dev/null 2>&1 || exit 1
	/etc/init.d/opl-netfleet start >/dev/null 2>&1 || exit 1
	rm -f "$$upgrade_state"
elif [ -s "$$upgrade_state" ]; then
	read -r backend was_enabled was_running core_enabled core_running core_preserved old_core_sha <"$$upgrade_state"
	if [ "$$backend" = native-mihomo ]; then
		if [ "$$core_enabled" = 1 ]; then
			/etc/init.d/opl-netfleet-core enable >/dev/null 2>&1 || exit 1
		else
			/etc/init.d/opl-netfleet-core disable >/dev/null 2>&1 || exit 1
		fi
		if [ "$$core_running" = 1 ]; then
			need_core_restart=1
			new_core_sha=$$(hash_core_runtime)
			if [ "$${core_preserved:-0}" = 1 ] && [ -n "$${old_core_sha:-}" ] && [ "$$old_core_sha" = "$$new_core_sha" ] && [ -x /usr/bin/netfleetd ]; then
				core_status=$$(/usr/bin/netfleetd gateway status 2>/dev/null || true)
				core_run=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.core_running' 2>/dev/null || true)
				core_ready=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.ready' 2>/dev/null || true)
				if [ "$$core_run" = true ] && [ "$$core_ready" = true ]; then
					need_core_restart=0
				fi
			fi
			if [ "$$need_core_restart" = 1 ]; then
				NETFLEET_PACKAGE_RESTORE=1 /etc/init.d/opl-netfleet-core restart >/dev/null 2>&1 || exit 1
				if [ -x /usr/bin/netfleetd ]; then
					ready=false
					for _ in 1 2 3 4 5 6 7 8 9 10; do
						core_status=$$(/usr/bin/netfleetd gateway status 2>/dev/null || true)
						ready=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.ready' 2>/dev/null || true)
						[ "$$ready" = true ] && break
						sleep 1
					done
					if [ "$$ready" != true ]; then
						/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || true
						exit 1
					fi
				fi
			fi
		else
			/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || exit 1
		fi
	else
		/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
		/etc/init.d/opl-netfleet-core disable >/dev/null 2>&1 || true
	fi
	/etc/init.d/opl-netfleet enable >/dev/null 2>&1 || exit 1
	NETFLEET_PACKAGE_RESTORE=1 /etc/init.d/opl-netfleet restart >/dev/null 2>&1 || exit 1
	rm -f "$$upgrade_state"
fi
for attempt in 1 2 3 4 5 6 7 8 9 10; do
	if [ -S /var/run/opl-netfleet/netfleetd.sock ] && /etc/init.d/opl-netfleet running >/dev/null 2>&1; then
		break
	fi
	sleep 1
done
if [ -x /etc/init.d/rpcd ]; then
	old_rpcd=$$(pidof rpcd 2>/dev/null || true)
	/etc/init.d/rpcd restart >/dev/null 2>&1 || true
	for _ in 1 2 3 4 5 6 7 8 9 10; do
		cur_rpcd=$$(pidof rpcd 2>/dev/null || true)
		if [ -n "$$cur_rpcd" ] && [ "$$cur_rpcd" != "$$old_rpcd" ] && ubus -v list opl-netfleet >/dev/null 2>&1; then
			break
		fi
		sleep 1
	done
fi
exit 0
endef

define Package/opl-netfleet/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
[ "$${PKG_UPGRADE:-0}" != 1 ] && [ "$${1:-}" != upgrade ] || exit 0
if [ -x /usr/bin/netfleetd ]; then
	/usr/bin/netfleetd action disable </dev/null >/dev/null 2>&1 || true
fi
/etc/init.d/opl-netfleet stop >/dev/null 2>&1 || true
/etc/init.d/opl-netfleet disable >/dev/null 2>&1 || true
/etc/init.d/opl-netfleet-core stop >/dev/null 2>&1 || true
for attempt in 1 2 3 4 5; do [ -z "$$(pidof mihomo 2>/dev/null || true)" ] && break; sleep 1; done
/etc/init.d/opl-netfleet-core disable >/dev/null 2>&1 || true
if [ -x /usr/bin/netfleetd ]; then
	/usr/bin/netfleetd gateway cleanup >/dev/null 2>&1 || true
	core_status=$$(/usr/bin/netfleetd gateway status 2>/dev/null || true)
	core_running=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.core_running' 2>/dev/null || true)
	core_clean=$$(printf '%s' "$$core_status" | jsonfilter -e '@.result.clean' 2>/dev/null || true)
	if [ "$$core_running" = true ] || [ "$$core_clean" = false ]; then
		printf '%s\n' 'opl-netfleet: dataplane cleanup unconfirmed; refusing removal' >&2
		exit 1
	fi
fi
exit 0
endef

define Package/opl-netfleet/postrm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
[ "$${PKG_UPGRADE:-0}" != 1 ] && [ "$${1:-}" != upgrade ] || exit 0
rm -rf /var/run/opl-netfleet /etc/opl-netfleet/native/run /etc/opl-netfleet/native/state
[ ! -x /etc/init.d/rpcd ] || /etc/init.d/rpcd restart >/dev/null 2>&1 || true
exit 0
endef

$(eval $(call BuildPackage,opl-netfleet))
