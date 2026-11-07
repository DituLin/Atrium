#import <Foundation/Foundation.h>
#import "APClientIO.h"
NS_ASSUME_NONNULL_BEGIN
typedef NSData * _Nullable (^APCompanionTransport)(NSDictionary *pairing, NSString *route, NSDictionary *body, BOOL (^cancelled)(void), NSError **error);
@interface APCompanionClient : NSObject
- (nullable instancetype)initWithStorage:(NSURL *)directory transport:(nullable APCompanionTransport)transport error:(NSError **)error;
- (BOOL)importPairing:(NSData *)data error:(NSError **)error;
- (BOOL)selectRoot:(NSURL *)root error:(NSError **)error;
- (BOOL)setDesiredState:(NSString *)state error:(NSError **)error;
// Call on a single background queue. UI controls are synchronized and cancel
// exports immediately; unknown network outcomes retain an exact durable grant.
- (BOOL)forgetLocalPairing:(NSError **)error;
- (void)tick;
- (NSDictionary *)status;
@end
NS_ASSUME_NONNULL_END
