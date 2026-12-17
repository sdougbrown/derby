#ifndef DERBY_IOS_VIEW_H
#define DERBY_IOS_VIEW_H

#ifdef __cplusplus
extern "C" {
#endif

// Returns a +1 retained RuneView* (UIView*) hosting Derby. Must be called on
// the UIKit main thread. Hand ownership to ARC via
// Unmanaged<UIView>.fromOpaque(raw).takeRetainedValue().
void *derby_create_view(void);

#ifdef __cplusplus
}
#endif

#endif
