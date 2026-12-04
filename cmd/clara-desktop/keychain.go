//go:build darwin && desktop && cgo && !desktopdev

package main

/*
#cgo darwin LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

static CFMutableDictionaryRef credentialQuery(const char *service, const char *account) {
	CFMutableDictionaryRef query = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFStringRef serviceString = CFStringCreateWithCString(kCFAllocatorDefault, service, kCFStringEncodingUTF8);
	CFStringRef accountString = CFStringCreateWithCString(kCFAllocatorDefault, account, kCFStringEncodingUTF8);
	if (!query || !serviceString || !accountString) {
		if (query) CFRelease(query);
		if (serviceString) CFRelease(serviceString);
		if (accountString) CFRelease(accountString);
		return NULL;
	}
	CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(query, kSecAttrService, serviceString);
	CFDictionarySetValue(query, kSecAttrAccount, accountString);
	CFRelease(serviceString);
	CFRelease(accountString);
	return query;
}

static OSStatus loadCredential(const char *service, const char *account, CFDataRef *data) {
	CFMutableDictionaryRef query = credentialQuery(service, account);
	if (!query) return errSecAllocate;
	CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
	CFTypeRef result = NULL;
	OSStatus status = SecItemCopyMatching(query, &result);
	CFRelease(query);
	if (status == errSecSuccess) {
		if (!result || CFGetTypeID(result) != CFDataGetTypeID()) {
			if (result) CFRelease(result);
			return errSecDecode;
		}
		*data = (CFDataRef)result;
	}
	return status;
}

static OSStatus saveCredential(const char *service, const char *account, const UInt8 *token, CFIndex length) {
	CFMutableDictionaryRef query = credentialQuery(service, account);
	if (!query) return errSecAllocate;
	CFDataRef data = CFDataCreate(kCFAllocatorDefault, token, length);
	if (!data) {
		CFRelease(query);
		return errSecAllocate;
	}
	const void *keys[] = {kSecValueData};
	const void *values[] = {data};
	CFDictionaryRef value = CFDictionaryCreate(kCFAllocatorDefault, keys, values, 1,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	OSStatus status = errSecAllocate;
	if (value) {
		status = SecItemUpdate(query, value);
		if (status == errSecItemNotFound) {
			CFDictionarySetValue(query, kSecValueData, data);
			status = SecItemAdd(query, NULL);
		}
		CFRelease(value);
	}
	CFRelease(data);
	CFRelease(query);
	return status;
}

static OSStatus deleteCredential(const char *service, const char *account) {
	CFMutableDictionaryRef query = credentialQuery(service, account);
	if (!query) return errSecAllocate;
	OSStatus status = SecItemDelete(query);
	CFRelease(query);
	return status;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type keychainCredentials struct{ service string }

func (k keychainCredentials) Load(instance string) (string, error) {
	service, account := C.CString(k.service), C.CString(instance)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	var data C.CFDataRef
	status := C.loadCredential(service, account, &data)
	switch status {
	case C.errSecSuccess:
		defer C.CFRelease(C.CFTypeRef(data))
		return C.GoStringN((*C.char)(unsafe.Pointer(C.CFDataGetBytePtr(data))), C.int(C.CFDataGetLength(data))), nil
	case C.errSecItemNotFound:
		return "", nil
	default:
		return "", fmt.Errorf("read macOS Keychain session: status %d", status)
	}
}

func (k keychainCredentials) Save(instance, token string) error {
	service, account := C.CString(k.service), C.CString(instance)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	status := C.saveCredential(service, account, (*C.UInt8)(unsafe.Pointer(unsafe.StringData(token))), C.CFIndex(len(token)))
	if status != C.errSecSuccess {
		return fmt.Errorf("save macOS Keychain session: status %d", status)
	}
	return nil
}

func (k keychainCredentials) Delete(instance string) error {
	service, account := C.CString(k.service), C.CString(instance)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	status := C.deleteCredential(service, account)
	if status != C.errSecSuccess && status != C.errSecItemNotFound {
		return fmt.Errorf("remove macOS Keychain session: status %d", status)
	}
	return nil
}
