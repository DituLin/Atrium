#import <Foundation/Foundation.h>
#import "APExporter.h"
NS_ASSUME_NONNULL_BEGIN
FOUNDATION_EXPORT id _Nullable APStrictJSON(NSData *data, NSUInteger limit, NSError **error);
FOUNDATION_EXPORT NSDictionary * _Nullable APDecodePairing(NSData *data, NSError **error);
FOUNDATION_EXPORT NSDictionary * _Nullable APDecodeGrant(NSData *data, NSDictionary *pairing, NSError **error);
FOUNDATION_EXPORT NSDictionary * _Nullable APDecodePoll(NSData *data, NSDictionary *pairing, NSNumber *generation, NSDate *now, NSError **error);
FOUNDATION_EXPORT NSData * _Nullable APClientJSON(id value, NSError **error);
FOUNDATION_EXPORT BOOL APClientKeys(NSDictionary *value, NSArray<NSString *> *required, NSArray<NSString *> *optional);
FOUNDATION_EXPORT BOOL APClientInteger(id value, int64_t minimum);
FOUNDATION_EXPORT BOOL APClientFail(NSError **error, NSString *code);
FOUNDATION_EXPORT NSString *APClientError(NSError * _Nullable error);
FOUNDATION_EXPORT BOOL APDecodeAccepted(NSData *data, NSError **error);
FOUNDATION_EXPORT NSDate * _Nullable APClientDate(id value);
FOUNDATION_EXPORT NSString *APClientTimestamp(NSDate *value);
NS_ASSUME_NONNULL_END
