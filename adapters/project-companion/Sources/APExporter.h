#import <Foundation/Foundation.h>
NS_ASSUME_NONNULL_BEGIN
extern NSString * const APExporterProfile;
extern NSString * const APExporterErrorDomain;
@interface APSelection : NSObject
@property(nonatomic, readonly, copy) NSArray<NSString *> *paths;
@property(nonatomic, readonly, copy) NSString *selectionDigest;
- (instancetype)init NS_UNAVAILABLE;
+ (instancetype)new NS_UNAVAILABLE;
@end
// Nonempty, ASCII-only relative paths. Returned values are immutable copies.
FOUNDATION_EXPORT APSelection * _Nullable APCreateSelection(NSArray<NSString *> *paths, NSError **error);
// Caller must already hold the selected directory's OS scope. This function
// grants no permission, never writes project files, and performs no network or
// subprocess operations. Timeout/cancellation checks are cooperative: a kernel
// syscall cannot be preempted here. A future broker must reject late responses.
FOUNDATION_EXPORT NSDictionary * _Nullable APExportDirectory(NSURL *root, APSelection *selection, NSTimeInterval timeoutSeconds, BOOL (^ _Nullable cancelled)(void), NSError **error);
FOUNDATION_EXPORT NSString *APErrorCode(NSError * _Nullable error);
NS_ASSUME_NONNULL_END
