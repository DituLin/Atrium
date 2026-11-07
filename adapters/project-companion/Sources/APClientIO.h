#import <Foundation/Foundation.h>
#import "APClientProtocol.h"
NS_ASSUME_NONNULL_BEGIN
FOUNDATION_EXPORT NSData * _Nullable APReadPrivateFile(NSURL *url, NSUInteger maximum, NSError **error);
FOUNDATION_EXPORT BOOL APWritePrivateFile(NSURL *directory, NSString *name, NSData *data, NSError **error);
FOUNDATION_EXPORT NSData * _Nullable APPostCompanion(NSDictionary *pairing, NSString *route, NSDictionary *body, BOOL (^ _Nullable cancelled)(void), NSError **error);
NS_ASSUME_NONNULL_END
