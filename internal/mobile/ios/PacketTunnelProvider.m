#import <NetworkExtension/NetworkExtension.h>
#import "PortraitCore.h"
#include <arpa/inet.h>

@interface PacketTunnelProvider : NEPacketTunnelProvider
@property dispatch_queue_t control;
@property dispatch_source_t timer;
@property uint64_t currentID;
@property uint64_t lastRequest;
@property BOOL configuring;
@property BOOL stopped;
@property(copy) void (^startup)(NSError *);
@end

@implementation PacketTunnelProvider
- (void)startTunnelWithOptions:(NSDictionary *)options completionHandler:(void (^)(NSError *))completion {
    self.control=dispatch_queue_create("io.portrait.vpn", DISPATCH_QUEUE_SERIAL);
    self.startup=completion;
    self.stopped=NO;
    NSString *group=[[NSBundle mainBundle] objectForInfoDictionaryKey:@"PortraitAppGroup"];
    NSURL *root=[[NSFileManager defaultManager] containerURLForSecurityApplicationGroupIdentifier:group];
    if(!root) { [self completeStart:[NSError errorWithDomain:@"Portrait" code:1 userInfo:@{NSLocalizedDescriptionKey:@"App Group is unavailable; check signing entitlements"}]]; return; }
    NSURL *dir=[root URLByAppendingPathComponent:@"mesh" isDirectory:YES];
    [[NSFileManager defaultManager] createDirectoryAtURL:dir withIntermediateDirectories:YES attributes:@{NSFileProtectionKey:NSFileProtectionCompleteUntilFirstUserAuthentication} error:nil];
    PortraitStart((char *)dir.path.UTF8String);
    self.timer=dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER,0,0,self.control);
    dispatch_source_set_timer(self.timer,DISPATCH_TIME_NOW,100*NSEC_PER_MSEC,20*NSEC_PER_MSEC);
    __weak PacketTunnelProvider *weakSelf=self;
    dispatch_source_set_event_handler(self.timer, ^{ [weakSelf poll:dir]; });
    dispatch_resume(self.timer);
}
- (void)completeStart:(NSError *)error {
    if(self.startup) { void (^callback)(NSError *)=self.startup; self.startup=nil; callback(error); }
}
- (void)poll:(NSURL *)dir {
    if(self.stopped || self.configuring) return;
    char *message=PortraitError();
    NSString *failure=[NSString stringWithUTF8String:message]; free(message);
    if(failure.length) {
        NSError *error=[NSError errorWithDomain:@"Portrait" code:2 userInfo:@{NSLocalizedDescriptionKey:failure}];
        [self completeStart:error]; [self cancelTunnelWithError:error]; return;
    }
    char *raw=PortraitRequest();
    NSData *data=[[NSString stringWithUTF8String:raw] dataUsingEncoding:NSUTF8StringEncoding]; free(raw);
    NSDictionary *request=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
    uint64_t identifier=[request[@"ID"] unsignedLongLongValue];
    if(identifier && identifier!=self.lastRequest) {
        self.lastRequest=identifier;
        self.configuring=YES;
        uint32_t bits=[request[@"Prefix"] unsignedIntValue];
        uint32_t mask=bits==0 ? 0 : 0xffffffffU << (32-bits);
        struct in_addr addr={.s_addr=htonl(mask)};
        NSString *netmask=[NSString stringWithUTF8String:inet_ntoa(addr)];
        NEPacketTunnelNetworkSettings *settings=[[NEPacketTunnelNetworkSettings alloc] initWithTunnelRemoteAddress:@"127.0.0.1"];
        settings.MTU=request[@"MTU"];
        settings.IPv4Settings=[[NEIPv4Settings alloc] initWithAddresses:@[request[@"Address"]] subnetMasks:@[netmask]];
        settings.IPv4Settings.includedRoutes=@[[[NEIPv4Route alloc] initWithDestinationAddress:request[@"Route"] subnetMask:netmask]];
        [self setTunnelNetworkSettings:settings completionHandler:^(NSError *error){
            dispatch_async(self.control, ^{
                self.configuring=NO;
                if(self.stopped) return;
                if(error) { PortraitReject(identifier,(char *)error.localizedDescription.UTF8String); [self completeStart:error]; return; }
                if(!PortraitAttachFlow(identifier)) return;
                self.currentID=identifier;
                [self readPackets:identifier];
                dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED,0), ^{ [self writePackets:identifier]; });
                [self completeStart:nil];
            });
        }];
    } else if (self.currentID && !PortraitFlowActive(self.currentID)) {
        self.currentID=0; self.configuring=YES;
        [self setTunnelNetworkSettings:nil completionHandler:^(NSError *error){
            dispatch_async(self.control, ^{ self.configuring=NO; });
        }];
    } else if (self.startup && [[NSFileManager defaultManager] fileExistsAtPath:[[dir URLByAppendingPathComponent:@"mobile-connection.json"] path]]) {
        // TUN was disabled in settings; keep the mesh service without routes.
        [self completeStart:nil];
    }
}
- (void)readPackets:(uint64_t)identifier {
    [self.packetFlow readPacketsWithCompletionHandler:^(NSArray<NSData *> *packets, NSArray<NSNumber *> *protocols){
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED,0), ^{
            for(NSData *packet in packets) {
                if(PortraitWritePacket(identifier,(void *)packet.bytes,(int)packet.length)<0) return;
            }
            dispatch_async(self.control, ^{
                if(!self.stopped && self.currentID==identifier && PortraitFlowActive(identifier)) [self readPackets:identifier];
            });
        });
    }];
}
- (void)writePackets:(uint64_t)identifier {
    unsigned char buffer[65535];
    for(;;) {
        int count=PortraitReadPacket(identifier,buffer,sizeof(buffer));
        if(count<=0) return;
        NSNumber *family=(buffer[0]>>4)==6 ? @(AF_INET6) : @(AF_INET);
        [self.packetFlow writePackets:@[[NSData dataWithBytes:buffer length:count]] withProtocols:@[family]];
    }
}
- (void)stopTunnelWithReason:(NEProviderStopReason)reason completionHandler:(void (^)(void))completion {
    dispatch_async(self.control, ^{
        self.stopped=YES;
        if(self.timer) { dispatch_source_cancel(self.timer); self.timer=nil; }
        [self completeStart:[NSError errorWithDomain:@"Portrait" code:3 userInfo:@{NSLocalizedDescriptionKey:@"VPN stopped"}]];
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED,0), ^{ PortraitStop(); completion(); });
    });
}
@end
