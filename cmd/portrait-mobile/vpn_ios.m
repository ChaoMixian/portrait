#import <Foundation/Foundation.h>
#import <NetworkExtension/NetworkExtension.h>
#include <stdlib.h>

static NSString *lastError = @"";
static BOOL connecting = NO;
char *portrait_data_dir(void) {
    NSString *group = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"PortraitAppGroup"];
    NSURL *root = [[NSFileManager defaultManager] containerURLForSecurityApplicationGroupIdentifier:group];
    if (!root) return NULL;
    NSURL *dir = [root URLByAppendingPathComponent:@"mesh" isDirectory:YES];
    [[NSFileManager defaultManager] createDirectoryAtURL:dir withIntermediateDirectories:YES attributes:@{NSFileProtectionKey:NSFileProtectionCompleteUntilFirstUserAuthentication} error:nil];
    return strdup(dir.path.UTF8String);
}
char *portrait_vpn_error(void) {
    @synchronized([NETunnelProviderManager class]) { return strdup(lastError.UTF8String); }
}
static void finish(NSError *error) {
    @synchronized([NETunnelProviderManager class]) { lastError=error ? error.localizedDescription : @""; connecting=NO; }
}
void portrait_connect(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @synchronized([NETunnelProviderManager class]) { if(connecting) return; connecting=YES; lastError=@""; }
        NSString *bundle = [[NSBundle mainBundle] bundleIdentifier];
        NSString *providerID = [bundle stringByAppendingString:@".vpn"];
        [NETunnelProviderManager loadAllFromPreferencesWithCompletionHandler:^(NSArray<NETunnelProviderManager *> *managers, NSError *error) {
            if(error) { finish(error); return; }
            NETunnelProviderManager *manager = nil;
            for (NETunnelProviderManager *candidate in managers) {
                NETunnelProviderProtocol *protocol = (NETunnelProviderProtocol *)candidate.protocolConfiguration;
                if ([protocol.providerBundleIdentifier isEqualToString:providerID]) { manager=candidate; break; }
            }
            if(!manager) manager=[[NETunnelProviderManager alloc] init];
            NETunnelProviderProtocol *protocol=[[NETunnelProviderProtocol alloc] init];
            protocol.providerBundleIdentifier=providerID;
            protocol.serverAddress=@"Portrait mesh";
            manager.protocolConfiguration=protocol;
            manager.localizedDescription=@"Portrait";
            manager.enabled=YES;
            [manager saveToPreferencesWithCompletionHandler:^(NSError *saveError){
                if(saveError) { finish(saveError); return; }
                [manager loadFromPreferencesWithCompletionHandler:^(NSError *loadError){
                    if(loadError) { finish(loadError); return; }
                    NSError *startError=nil;
                    [manager.connection startVPNTunnelAndReturnError:&startError];
                    finish(startError);
                }];
            }];
        }];
    });
}
