-- Optional OpenWrt prometheus-node-exporter-lua collector. Read AP-side
-- retry and failure counters when the radio driver exposes them through iw.
local ubus = require "ubus"

local function scrape()
    local retries = metric("wifi_station_transmit_retries_total", "counter")
    local failed = metric("wifi_station_transmit_failed_total", "counter")
    local bus = ubus.connect()
    local objects = bus:objects()
    bus:close()
    for _, object in ipairs(objects) do
        local dev = object:match("^hostapd%.([%w_][%w_.%-]*)$")
        if dev and #dev <= 15 then
            local dump = io.popen("/usr/sbin/iw dev " .. dev .. " station dump", "r")
            if dump then
                local station
                for line in dump:lines() do
                    if line:match("^Station ") then
                        station = line:match("^Station (%x%x:%x%x:%x%x:%x%x:%x%x:%x%x)%s")
                    elseif station then
                        local key, value = line:match("^%s*tx (%a+):%s*(%d+)%s*$")
                        if key == "retries" then
                            retries({ifname = dev, mac = station}, value)
                        elseif key == "failed" then
                            failed({ifname = dev, mac = station}, value)
                        end
                    end
                end
                dump:close()
            end
        end
    end
end

return {scrape = scrape}
