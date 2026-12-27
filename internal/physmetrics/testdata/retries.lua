-- Fixture only. Neither a radio nor the OpenWrt bus is accessed.
local calls = 0
package.preload.ubus = function()
    return {connect = function()
        return {
            objects = function()
                return {"network.wireless", "hostapd.bad;port", "hostapd.wlan0", "hostapd.-x"}
            end,
            close = function() end
        }
    end}
end
local lines = {
    "Station 02:00:00:00:01:00 (on wlan0)",
    "  tx packets: 4",
    "  tx retries:  7",
    "  tx failed: 1",
    "Station invalid",
    "  tx failed: 8",
    "Station 02:00:00:00:01:01 (on wlan0)",
    "  tx failed: 0"
}
io.popen = function(cmd)
    assert(cmd == "/usr/sbin/iw dev wlan0 station dump")
    calls = calls + 1
    return {
        lines = function()
            local i = 0
            return function()
                i = i + 1
                return lines[i]
            end
        end,
        close = function() end
    }
end
function metric(name, kind)
    assert(kind == "counter")
    return function(t, n)
        print(name .. '{ifname="' .. t.ifname .. '",mac="' .. t.mac .. '"} ' .. n)
    end
end
dofile("openwrt/lk_wifi_retries.lua").scrape()
assert(calls == 1)
