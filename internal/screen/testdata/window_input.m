#import <Cocoa/Cocoa.h>

// A disposable, two-window AppKit target for the opt-in background-input test.
// It never opens documents or activates another application.
static NSString *outputPath;
static NSMutableArray<NSWindow *> *windows;
static NSMutableArray<NSTextView *> *editors;
static NSMutableArray *events;

static void report(void) {
    NSMutableArray *state = [NSMutableArray array];
    for (NSUInteger i = 0; i < windows.count; i++) {
        NSWindow *w = windows[i];
        NSRect f = w.frame;
        [state addObject:@{@"id": @(w.windowNumber), @"x": @(f.origin.x),
            @"y": @(NSScreen.screens[0].frame.size.height - NSMaxY(f)),
            @"width": @(f.size.width), @"height": @(f.size.height),
            @"text": editors[i].string}];
    }
    NSDictionary *result = @{@"pid": @(getpid()), @"windows": state, @"events": events};
    [[NSJSONSerialization dataWithJSONObject:result options:0 error:nil]
        writeToFile:outputPath atomically:YES];
}

@interface InputTestApplication : NSApplication
@end
@implementation InputTestApplication
- (void)sendEvent:(NSEvent *)event {
    [events addObject:@{@"type": @(event.type), @"window": @(event.windowNumber),
        @"flags": @(event.modifierFlags)}];
    [super sendEvent:event];
    report();
}
@end

int main(int argc, char **argv) {
    @autoreleasepool {
        if (argc != 2) return 2;
        outputPath = [NSString stringWithUTF8String:argv[1]];
        windows = [NSMutableArray array];
        editors = [NSMutableArray array];
        events = [NSMutableArray array];
        [InputTestApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        for (int i = 0; i < 2; i++) {
            NSWindow *w = [[NSWindow alloc] initWithContentRect:NSMakeRect(120 + i * 80, 160 + i * 60, 420, 260)
                styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
            w.title = [NSString stringWithFormat:@"Portrait input fixture %d", i];
            NSTextView *editor = [[NSTextView alloc] initWithFrame:w.contentView.bounds];
            editor.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
            [w.contentView addSubview:editor];
            [w makeFirstResponder:editor];
            [w orderBack:nil];
            [windows addObject:w];
            [editors addObject:editor];
        }
        [windows[0] makeKeyWindow];
        report();
        [NSApp run];
    }
}
