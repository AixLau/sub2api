package main

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security -framework SystemConfiguration
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <SystemConfiguration/SystemConfiguration.h>
#include <stdlib.h>
#include <string.h>

static char *utf8(CFStringRef value) {
    if (value == NULL || CFGetTypeID(value) != CFStringGetTypeID()) return NULL;
    CFIndex size = CFStringGetMaximumSizeForEncoding(CFStringGetLength(value), kCFStringEncodingUTF8) + 1;
    char *out = malloc(size);
    if (out != NULL && !CFStringGetCString(value, out, size, kCFStringEncodingUTF8)) {
        free(out);
        return NULL;
    }
    return out;
}

static char *primaryService(void) {
    CFStringRef paths[] = {CFSTR("State:/Network/Global/IPv4"), CFSTR("State:/Network/Global/IPv6")};
    for (int i = 0; i < 2; i++) {
        CFDictionaryRef state = SCDynamicStoreCopyValue(NULL, paths[i]);
        if (state == NULL) continue;
        char *id = utf8(CFDictionaryGetValue(state, kSCDynamicStorePropNetPrimaryService));
        CFRelease(state);
        if (id != NULL) return id;
    }
    return NULL;
}

static SCNetworkProtocolRef copyProxies(SCPreferencesRef prefs, const char *serviceID) {
    CFStringRef id = CFStringCreateWithCString(NULL, serviceID, kCFStringEncodingUTF8);
    if (id == NULL) return NULL;
    SCNetworkServiceRef service = SCNetworkServiceCopy(prefs, id);
    CFRelease(id);
    if (service == NULL) return NULL;
    SCNetworkProtocolRef protocol = SCNetworkServiceCopyProtocol(service, kSCNetworkProtocolTypeProxies);
    CFRelease(service);
    return protocol;
}

static Boolean enabled(CFDictionaryRef config, CFStringRef key) {
    if (config == NULL) return false;
    CFTypeRef value = CFDictionaryGetValue(config, key);
    if (value == NULL) return false;
    if (CFGetTypeID(value) == CFBooleanGetTypeID()) return CFBooleanGetValue(value);
    int number = 0;
    return CFGetTypeID(value) == CFNumberGetTypeID() &&
        CFNumberGetValue(value, kCFNumberIntType, &number) && number != 0;
}

static Boolean hasActiveProxy(CFDictionaryRef config) {
    return enabled(config, kSCPropNetProxiesHTTPEnable) ||
           enabled(config, kSCPropNetProxiesHTTPSEnable) ||
           enabled(config, kSCPropNetProxiesSOCKSEnable) ||
           enabled(config, kSCPropNetProxiesProxyAutoDiscoveryEnable) ||
           enabled(config, kSCPropNetProxiesProxyAutoConfigEnable);
}

static int readPAC(const char *serviceID, char **url, int *active, int *conflict, int *flagPresent) {
    SCPreferencesRef prefs = SCPreferencesCreate(NULL, CFSTR("AixLau Codex Desktop"), NULL);
    if (prefs == NULL) return SCError();
    SCNetworkProtocolRef protocol = copyProxies(prefs, serviceID);
    int status = 0;
    if (protocol == NULL) {
        status = kSCStatusNoKey;
    } else {
        CFDictionaryRef config = SCNetworkProtocolGetConfiguration(protocol);
        if (config != NULL) {
            *url = utf8(CFDictionaryGetValue(config, kSCPropNetProxiesProxyAutoConfigURLString));
            *active = enabled(config, kSCPropNetProxiesProxyAutoConfigEnable);
            *conflict = hasActiveProxy(config);
            *flagPresent = CFDictionaryContainsKey(config, kSCPropNetProxiesProxyAutoConfigEnable);
        }
        CFRelease(protocol);
    }
    CFRelease(prefs);
    return status;
}

// Commit only when the PAC values still match the snapshot, or the PAC being removed is ours.
static int writePAC(const char *serviceID, const char *originalURL, int originalFlag, const char *pacURL, int install) {
    int result = 0;
    AuthorizationRef auth = NULL;
    AuthorizationItem right = {"system.services.systemconfiguration.network", 0, NULL, 0};
    AuthorizationRights rights = {1, &right};
    result = AuthorizationCreate(&rights, kAuthorizationEmptyEnvironment,
        kAuthorizationFlagInteractionAllowed | kAuthorizationFlagExtendRights | kAuthorizationFlagPreAuthorize, &auth);
    if (result != errAuthorizationSuccess) return result;

    SCPreferencesRef prefs = SCPreferencesCreateWithAuthorization(NULL, CFSTR("AixLau Codex Desktop"), NULL, auth);
    SCNetworkProtocolRef protocol = NULL;
    CFStringRef currentURL = NULL;
    CFStringRef newURL = NULL;
    CFMutableDictionaryRef updated = NULL;
    CFNumberRef flag = NULL;
    Boolean locked = false;
    if (prefs == NULL || !(locked = SCPreferencesLock(prefs, false))) {
        result = SCError();
        goto done;
    }
    SCPreferencesSynchronize(prefs);
    protocol = copyProxies(prefs, serviceID);
    if (protocol == NULL) {
        result = install ? kSCStatusNoKey : 0;
        goto done;
    }
    CFDictionaryRef current = SCNetworkProtocolGetConfiguration(protocol);
    CFStringRef stored = current == NULL ? NULL : CFDictionaryGetValue(current, kSCPropNetProxiesProxyAutoConfigURLString);
    const char *expected = install ? originalURL : pacURL;
    currentURL = CFStringCreateWithCString(NULL, expected, kCFStringEncodingUTF8);
    if (currentURL == NULL) {
        result = kSCStatusFailed;
        goto done;
    }
    Boolean same = stored == NULL ? expected[0] == '\0' : CFEqual(stored, currentURL);
    if (install && (!same || hasActiveProxy(current) ||
        (current != NULL && CFDictionaryContainsKey(current, kSCPropNetProxiesProxyAutoConfigEnable)) != originalFlag)) {
        result = kSCStatusStale;
        goto done;
    }
    if (!install && !same) goto done;
    updated = current != NULL ? CFDictionaryCreateMutableCopy(NULL, 0, current) :
        CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (updated == NULL) {
        result = kSCStatusFailed;
        goto done;
    }
    const char *replacement = install ? pacURL : originalURL;
    if (replacement[0] != '\0') {
        newURL = CFStringCreateWithCString(NULL, replacement, kCFStringEncodingUTF8);
        if (newURL == NULL) {
            result = kSCStatusFailed;
            goto done;
        }
        CFDictionarySetValue(updated, kSCPropNetProxiesProxyAutoConfigURLString, newURL);
    } else {
        CFDictionaryRemoveValue(updated, kSCPropNetProxiesProxyAutoConfigURLString);
    }
    if (install || originalFlag) {
        int value = install;
        flag = CFNumberCreate(NULL, kCFNumberIntType, &value);
        if (flag == NULL) {
            result = kSCStatusFailed;
            goto done;
        }
        CFDictionarySetValue(updated, kSCPropNetProxiesProxyAutoConfigEnable, flag);
    } else {
        CFDictionaryRemoveValue(updated, kSCPropNetProxiesProxyAutoConfigEnable);
    }
    if (!SCNetworkProtocolSetConfiguration(protocol, updated) ||
        !SCPreferencesCommitChanges(prefs) || !SCPreferencesApplyChanges(prefs)) result = SCError();

done:
    if (flag != NULL) CFRelease(flag);
    if (updated != NULL) CFRelease(updated);
    if (newURL != NULL) CFRelease(newURL);
    if (currentURL != NULL) CFRelease(currentURL);
    if (protocol != NULL) CFRelease(protocol);
    if (locked) SCPreferencesUnlock(prefs);
    if (prefs != NULL) CFRelease(prefs);
    AuthorizationFree(auth, kAuthorizationFlagDefaults);
    return result;
}

static CFMutableDictionaryRef keychainQuery(void) {
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, CFSTR("me.aixlau.codex-desktop-proxy"));
    CFDictionarySetValue(query, kSecAttrAccount, CFSTR("desktop-device"));
    return query;
}

static OSStatus storeCredential(const unsigned char *bytes, int size) {
    CFMutableDictionaryRef query = keychainQuery();
    CFDataRef secret = CFDataCreate(NULL, bytes, size);
    CFDictionarySetValue(query, kSecValueData, secret);
    OSStatus result = SecItemAdd(query, NULL);
    CFRelease(secret);
    CFRelease(query);
    return result;
}

static OSStatus readCredential(unsigned char *bytes, CFIndex capacity, int *length) {
    CFMutableDictionaryRef query = keychainQuery();
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFTypeRef out = NULL;
    OSStatus result = SecItemCopyMatching(query, &out);
    if (result == errSecSuccess) {
        CFIndex size = CFDataGetLength(out);
        if (size > capacity) result = errSecDecode;
        else {
            memcpy(bytes, CFDataGetBytePtr(out), size);
            *length = (int)size;
        }
    }
    if (out != NULL) CFRelease(out);
    CFRelease(query);
    return result;
}

static OSStatus deleteCredential(void) {
    CFMutableDictionaryRef query = keychainQuery();
    OSStatus result = SecItemDelete(query);
    CFRelease(query);
    return result == errSecItemNotFound ? errSecSuccess : result;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type macPAC struct {
	Service     string
	URL         string
	FlagPresent bool
}

func currentNetworkService() string {
	value := C.primaryService()
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value)
}

func readMacPAC(service string) (macPAC, bool, bool, error) {
	id := C.CString(service)
	defer C.free(unsafe.Pointer(id))
	var url *C.char
	var active, conflict, flag C.int
	status := C.readPAC(id, &url, &active, &conflict, &flag)
	defer C.free(unsafe.Pointer(url))
	if status != 0 {
		return macPAC{}, false, false, fmt.Errorf("read macOS network proxy: %s", C.GoString(C.SCErrorString(status)))
	}
	return macPAC{Service: service, URL: C.GoString(url), FlagPresent: flag != 0}, active != 0, conflict != 0, nil
}

func (p macPAC) write(install bool) error {
	service, previous, local := C.CString(p.Service), C.CString(p.URL), C.CString(pacURL)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(previous))
	defer C.free(unsafe.Pointer(local))
	var flag, mode C.int
	if p.FlagPresent {
		flag = 1
	}
	if install {
		mode = 1
	}
	if status := C.writePAC(service, previous, flag, local, mode); status != 0 {
		if status < 0 {
			return fmt.Errorf("macOS network authorization returned %d", status)
		}
		return fmt.Errorf("write macOS network proxy: %s", C.GoString(C.SCErrorString(status)))
	}
	return nil
}

func storeMacCredential(credential []byte) error {
	if status := C.storeCredential((*C.uchar)(unsafe.Pointer(&credential[0])), C.int(len(credential))); status != 0 {
		return fmt.Errorf("save device credential to macOS Keychain: %d", status)
	}
	return nil
}

func readMacCredential() ([]byte, error) {
	buffer := make([]byte, 96)
	var length C.int
	if status := C.readCredential((*C.uchar)(unsafe.Pointer(&buffer[0])), C.CFIndex(len(buffer)), &length); status != 0 {
		return nil, fmt.Errorf("read device credential from macOS Keychain: %d", status)
	}
	return buffer[:length], nil
}

func deleteMacCredential() error {
	if status := C.deleteCredential(); status != 0 {
		return fmt.Errorf("remove device credential from macOS Keychain: %d", status)
	}
	return nil
}
