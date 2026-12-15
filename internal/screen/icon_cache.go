//go:build !android && !ios

package screen

import (
	"errors"
	"sync"
)

type cachedIcon struct {
	data        []byte
	contentType string
	miss        bool
}

var (
	iconCacheMu sync.RWMutex
	iconCache   = make(map[string]cachedIcon)
)

const maxCachedIcons = 512

func cachedAppIcon(appID, appPath, appIcon string) ([]byte, string, error) {
	key := appPath + "\x00" + appID + "\x00" + appIcon
	if key == "\x00\x00" {
		return nil, "", errors.New("screen: icon key is empty")
	}
	iconCacheMu.RLock()
	entry, ok := iconCache[key]
	iconCacheMu.RUnlock()
	if ok {
		if entry.miss {
			return nil, "", errors.New("screen: icon not found")
		}
		return entry.data, entry.contentType, nil
	}
	data, contentType, err := platformAppIcon(appID, appPath, appIcon)
	iconCacheMu.Lock()
	if len(iconCache) >= maxCachedIcons {
		clear(iconCache)
	}
	if err != nil || len(data) == 0 {
		iconCache[key] = cachedIcon{miss: true}
		iconCacheMu.Unlock()
		if err != nil {
			return nil, "", err
		}
		return nil, "", errors.New("screen: icon not found")
	}
	if contentType == "" {
		contentType = "image/png"
	}
	iconCache[key] = cachedIcon{data: data, contentType: contentType}
	iconCacheMu.Unlock()
	return data, contentType, nil
}
