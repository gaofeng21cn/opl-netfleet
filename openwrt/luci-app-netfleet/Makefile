include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-netfleet
PKG_VERSION:=0.9.76
PKG_RELEASE:=
PKG_LICENSE:=MIT
PKG_MAINTAINER:=OPL NetFleet

include $(INCLUDE_DIR)/package.mk

NETFLEET_VIEW_VERSION:=v$(subst .,_,$(PKG_VERSION))

define Package/luci-app-netfleet
  SECTION:=luci
  CATEGORY:=LuCI
  TITLE:=OPL NetFleet status and recovery interface
  DEPENDS:=+luci-base +opl-netfleet +USE_APK:luci-app-attendedsysupgrade +USE_APK:uclient-fetch
  EXTRA_DEPENDS:=opl-netfleet (>=0.9.44)
  PKGARCH:=all
endef

define Package/luci-app-netfleet/description
  Native LuCI status, configuration, and recovery interface for OPL NetFleet.
endef

define Build/Compile
endef

define Package/luci-app-netfleet/install
	$(INSTALL_DIR) $(1)/www/luci-static/resources/netfleet/app
	$(INSTALL_DIR) $(1)/www/luci-static/resources/view/netfleet
	$(INSTALL_DIR) $(1)/usr/share/luci/menu.d
	$(INSTALL_DIR) $(1)/usr/share/rpcd/acl.d
	$(INSTALL_DATA) ./htdocs/luci-static/resources/netfleet/api.js $(1)/www/luci-static/resources/netfleet/api.js
	$(CP) ./htdocs/luci-static/resources/netfleet/app/. $(1)/www/luci-static/resources/netfleet/app/
	find $(1)/www/luci-static/resources/netfleet/app -type d -exec chmod 0755 {} +
	find $(1)/www/luci-static/resources/netfleet/app -type f -exec chmod 0644 {} +
	$(INSTALL_DATA) ./htdocs/luci-static/resources/view/netfleet/overview.js $(1)/www/luci-static/resources/view/netfleet/overview.js
	sh ./stage-assets.sh $(1)/www/luci-static/resources $(NETFLEET_VIEW_VERSION)
	$(INSTALL_DATA) ./root/usr/share/luci/menu.d/luci-app-netfleet.json $(1)/usr/share/luci/menu.d/luci-app-netfleet.json
	$(INSTALL_DATA) ./root/usr/share/rpcd/acl.d/luci-app-netfleet.json $(1)/usr/share/rpcd/acl.d/luci-app-netfleet.json
	$(if $(CONFIG_USE_APK),$(INSTALL_DIR) $(1)/usr/libexec)
	$(if $(CONFIG_USE_APK),$(CP) ./root/lib $(1)/)
	$(if $(CONFIG_USE_APK),$(CP) ./root/usr/libexec/. $(1)/usr/libexec/)
	$(if $(CONFIG_USE_APK),$(INSTALL_DIR) $(1)/usr/share/netfleet-firmware)
	$(if $(CONFIG_USE_APK),$(INSTALL_BIN) ./root/usr/share/netfleet-firmware/restore-defaults $(1)/usr/share/netfleet-firmware/restore-defaults)
	$(if $(CONFIG_USE_APK),$(INSTALL_DATA) ./htdocs/luci-static/resources/view/netfleet/firmware.js $(1)/www/luci-static/resources/view/netfleet/firmware.js)
	$(if $(CONFIG_USE_APK),$(INSTALL_DATA) ./root/usr/share/luci/menu.d/luci-app-netfleet-firmware.json $(1)/usr/share/luci/menu.d/luci-app-netfleet-firmware.json)
	$(if $(CONFIG_USE_APK),$(INSTALL_DATA) ./root/usr/share/rpcd/acl.d/luci-app-netfleet-firmware.json $(1)/usr/share/rpcd/acl.d/luci-app-netfleet-firmware.json)
endef

define Package/luci-app-netfleet/postinst
#!/bin/sh
if [ -n "$${IPKG_INSTROOT}" ]; then
	if [ -f "$${IPKG_INSTROOT}/usr/share/netfleet-firmware/restore-defaults" ]; then
		mkdir -p "$${IPKG_INSTROOT}/etc/uci-defaults" || exit 1
		cp "$${IPKG_INSTROOT}/usr/share/netfleet-firmware/restore-defaults" "$${IPKG_INSTROOT}/etc/uci-defaults/00-netfleet-firmware-restore" || exit 1
	fi
	exit 0
fi
[ -n "$${IPKG_INSTROOT}" ] || {
	changed=0
	rpcd_timeout=$$(uci -q get 'rpcd.@rpcd[0].timeout' 2>/dev/null || true)
	case "$$rpcd_timeout" in
		''|*[!0-9]*) uci set 'rpcd.@rpcd[0].timeout=300' || exit 1; changed=1 ;;
		*) [ "$$rpcd_timeout" -ge 300 ] || { uci set 'rpcd.@rpcd[0].timeout=300' || exit 1; changed=1; } ;;
	esac
	uhttpd_timeout=$$(uci -q get 'uhttpd.main.script_timeout' 2>/dev/null || true)
	case "$$uhttpd_timeout" in
		''|*[!0-9]*) uci set 'uhttpd.main.script_timeout=300' || exit 1; changed=1 ;;
		*) [ "$$uhttpd_timeout" -ge 300 ] || { uci set 'uhttpd.main.script_timeout=300' || exit 1; changed=1; } ;;
	esac
	if [ "$$changed" = 1 ]; then
		uci commit rpcd && uci commit uhttpd || {
			printf '%s\n' 'luci-app-netfleet: cannot configure RPC execution timeout' >&2
			exit 1
		}
	fi
	rm -f /tmp/luci-indexcache.*
	rm -rf /tmp/luci-modulecache/
	if [ -x /etc/init.d/rpcd ]; then
		old_rpcd=$$(pidof rpcd 2>/dev/null || true)
		/etc/init.d/rpcd restart 2>/dev/null || true
		for _ in 1 2 3 4 5 6 7 8 9 10; do
			cur_rpcd=$$(pidof rpcd 2>/dev/null || true)
			if [ -n "$$cur_rpcd" ] && [ "$$cur_rpcd" != "$$old_rpcd" ] && ubus -v list opl-netfleet >/dev/null 2>&1; then
				break
			fi
			sleep 1
		done
	fi
	[ "$$changed" = 1 ] || exit 0
	/etc/init.d/uhttpd restart 2>/dev/null
	exit 0
}
endef

$(eval $(call BuildPackage,luci-app-netfleet))
