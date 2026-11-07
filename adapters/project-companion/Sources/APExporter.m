#import "APExporter.h"
#import <CommonCrypto/CommonDigest.h>
#include <sys/stat.h>
#include <fcntl.h>
#include <unistd.h>
#include <errno.h>
#include <math.h>
#include <string.h>
#include <mach/mach_time.h>

NSString * const APExporterProfile = @"selected-text-v1";
NSString * const APExporterErrorDomain = @"AtriumProjectExporter";
static BOOL APFail(NSError **error, NSString *code) {
 if(error) *error=[NSError errorWithDomain:APExporterErrorDomain code:1 userInfo:@{NSLocalizedDescriptionKey:code}];
 return NO;
}
NSString *APErrorCode(NSError *error) {
 if(![error.domain isEqual:APExporterErrorDomain]) return @"project_access_unavailable";
 return error.localizedDescription;
}
static NSString *APHash(NSData *data) {
 unsigned char hash[CC_SHA256_DIGEST_LENGTH];CC_SHA256(data.bytes,(CC_LONG)data.length,hash);
 NSMutableString *value=[NSMutableString stringWithCapacity:64];for(int i=0;i<CC_SHA256_DIGEST_LENGTH;i++)[value appendFormat:@"%02x",hash[i]];return value;
}
@interface APSelection ()
@property(nonatomic, readwrite, copy) NSArray<NSString *> *paths;
@property(nonatomic, readwrite, copy) NSString *selectionDigest;
- (instancetype)initWithPaths:(NSArray *)paths digest:(NSString *)digest;
@end
@implementation APSelection
- (instancetype)initWithPaths:(NSArray *)paths digest:(NSString *)digest {if((self=[super init])){_paths=[paths copy];_selectionDigest=[digest copy];}return self;}
@end
static BOOL APComponent(NSString *part) {
 const char *s=part.UTF8String;if(!s || strlen(s)==0 || strlen(s)>128 || strlen(s)!=[part lengthOfBytesUsingEncoding:NSUTF8StringEncoding])return NO;
 for(size_t i=0;s[i];i++){unsigned char c=s[i];if(!((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')||(i>0&&(c=='.'||c=='_'||c=='-'))))return NO;}
 NSString *lower=part.lowercaseString;
 for(NSString *secret in @[@"secret",@"credential",@"password",@"token",@"id_rsa",@"id_ed25519",@"id_ecdsa",@"private_key",@"apikey",@"api_key"]){if([lower containsString:secret])return NO;}
 for(NSString *suffix in @[@".pem",@".key",@".p12",@".pfx",@".keystore",@".sqlite",@".sqlite3",@".db",@".mobileprovision"]){if([lower hasSuffix:suffix])return NO;}
 return YES;
}
APSelection *APCreateSelection(NSArray<NSString *> *paths, NSError **error) {
 if(error)*error=nil;
 if(![paths isKindOfClass:NSArray.class]||paths.count<1||paths.count>8){APFail(error,@"project_input_invalid");return nil;}
 NSMutableArray<NSString *> *copy=[NSMutableArray array];NSMutableDictionary *prefixes=[NSMutableDictionary dictionary];
 for(id item in paths){
  if(![item isKindOfClass:NSString.class]||[item lengthOfBytesUsingEncoding:NSUTF8StringEncoding]>256){APFail(error,@"project_input_invalid");return nil;}
  NSString *path=[item copy];NSArray *parts=[path componentsSeparatedByString:@"/"];
  if(parts.count>8){APFail(error,@"project_input_invalid");return nil;}
  NSString *prefix=@"";
  for(NSString *part in parts){if(!APComponent(part)){APFail(error,@"project_input_invalid");return nil;}prefix=prefix.length?[prefix stringByAppendingFormat:@"/%@",part]:part;NSString *old=prefixes[prefix.lowercaseString];if(old&&![old isEqual:prefix]){APFail(error,@"project_input_invalid");return nil;}prefixes[prefix.lowercaseString]=prefix;}
  for(NSString *old in copy){if([old isEqual:path]||[path hasPrefix:[old stringByAppendingString:@"/"]]||[old hasPrefix:[path stringByAppendingString:@"/"]]){APFail(error,@"project_input_invalid");return nil;}}
  [copy addObject:path];
 }
 [copy sortUsingSelector:@selector(compare:)];
 NSDictionary *identity=@{@"schema":@1,@"profile":APExporterProfile,@"paths":copy,@"limits":@{@"max_files":@8,@"max_file_bytes":@8192,@"max_total_bytes":@32768,@"max_response_bytes":@65536}};
 NSData *raw=[NSJSONSerialization dataWithJSONObject:identity options:NSJSONWritingSortedKeys|NSJSONWritingWithoutEscapingSlashes error:NULL];
 return [[APSelection alloc] initWithPaths:copy digest:APHash(raw)];
}
@interface APNode : NSObject {
 @public struct stat initial;
}
@property int fd;
@property int parentFD;
@property(copy) NSString *name;
@property BOOL directory;
@end
@implementation APNode
- (instancetype)init {if((self=[super init])){_fd=-1;_parentFD=-1;}return self;}
- (void)dealloc {if(_fd>=0)close(_fd);}
@end
static BOOL APSame(struct stat a,struct stat b,BOOL directory) {
 if(a.st_dev!=b.st_dev||a.st_ino!=b.st_ino||(a.st_mode&S_IFMT)!=(b.st_mode&S_IFMT))return NO;
 if(directory)return S_ISDIR(b.st_mode);
 return S_ISREG(b.st_mode)&&b.st_nlink==1&&a.st_nlink==b.st_nlink&&a.st_size==b.st_size&&a.st_mtimespec.tv_sec==b.st_mtimespec.tv_sec&&a.st_mtimespec.tv_nsec==b.st_mtimespec.tv_nsec&&a.st_ctimespec.tv_sec==b.st_ctimespec.tv_sec&&a.st_ctimespec.tv_nsec==b.st_ctimespec.tv_nsec;
}
static BOOL APStillBound(APNode *node) {
 struct stat opened,current;
 if(fstat(node.fd,&opened)!=0||!APSame(node->initial,opened,node.directory))return NO;
 int status=node.parentFD<0?lstat(node.name.fileSystemRepresentation,&current):fstatat(node.parentFD,node.name.fileSystemRepresentation,&current,AT_SYMLINK_NOFOLLOW);
 return status==0&&APSame(node->initial,current,node.directory);
}
static BOOL APCheck(uint64_t start,double seconds,BOOL(^cancelled)(void),NSError **error) {
 if(cancelled&&cancelled())return APFail(error,@"project_request_cancelled");
 mach_timebase_info_data_t tb;mach_timebase_info(&tb);
 double elapsed=(double)(mach_continuous_time()-start)*(double)tb.numer/(double)tb.denom/1e9;
 if(elapsed>=seconds)return APFail(error,@"project_deadline_exceeded");return YES;
}
static APNode *APOpen(APNode *parent,NSString *component,BOOL directory,dev_t device,NSError **error) {
 struct stat before;
 if(fstatat(parent.fd,component.fileSystemRepresentation,&before,AT_SYMLINK_NOFOLLOW)!=0){APFail(error,@"project_access_unavailable");return nil;}
 if(before.st_dev!=device|| (directory?!S_ISDIR(before.st_mode):(!S_ISREG(before.st_mode)||before.st_nlink!=1))){APFail(error,@"project_path_unsafe");return nil;}
 APNode *node=[APNode new];node.parentFD=parent.fd;node.name=component;node.directory=directory;
 node.fd=openat(parent.fd,component.fileSystemRepresentation,O_RDONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC|(directory?O_DIRECTORY:0));
 if(node.fd<0){APFail(error,@"project_access_unavailable");return nil;}
 if(fstat(node.fd,&node->initial)!=0||!APSame(before,node->initial,directory)){APFail(error,@"project_changed_during_read");return nil;}
 // On case-insensitive volumes opening the wrong spelling otherwise succeeds.
 char actual[PATH_MAX];
 if(fcntl(node.fd,F_GETPATH,actual)!=0||![[[NSString stringWithUTF8String:actual] lastPathComponent] isEqual:component]){APFail(error,@"project_path_unsafe");return nil;}
 return node;
}
NSDictionary *APExportDirectory(NSURL *root,APSelection *selection,NSTimeInterval timeout,BOOL(^cancelled)(void),NSError **error) {
 if(error)*error=nil;
 if(![root isKindOfClass:NSURL.class]||!root.isFileURL||![root.path hasPrefix:@"/"]||![selection isKindOfClass:APSelection.class]||!isfinite(timeout)||timeout<=0||timeout>15){APFail(error,@"project_input_invalid");return nil;}
 APSelection *normalized=APCreateSelection(selection.paths,error);
 if(!normalized||![normalized.selectionDigest isEqual:selection.selectionDigest]){APFail(error,@"project_input_invalid");return nil;}
 uint64_t start=mach_continuous_time();NSDate *observed=[NSDate date];
 if(!APCheck(start,timeout,cancelled,error))return nil;
 APNode *base=[APNode new];base.name=root.path;base.directory=YES;
 struct stat before;
 if(lstat(base.name.fileSystemRepresentation,&before)!=0){APFail(error,@"project_access_unavailable");return nil;}
 if(!S_ISDIR(before.st_mode)){APFail(error,@"project_path_unsafe");return nil;}
 base.fd=open(base.name.fileSystemRepresentation,O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC);
 if(base.fd<0){APFail(error,@"project_access_unavailable");return nil;}
 if(fstat(base.fd,&base->initial)!=0||!APSame(before,base->initial,YES)){APFail(error,@"project_changed_during_read");return nil;}
 NSMutableArray<APNode *> *nodes=[NSMutableArray arrayWithObject:base];NSMutableArray *files=[NSMutableArray array];NSUInteger total=0;
 for(NSString *path in normalized.paths){
  if(!APCheck(start,timeout,cancelled,error))return nil;
  NSArray *parts=[path componentsSeparatedByString:@"/"];APNode *node=base;
  for(NSUInteger i=0;i<parts.count;i++){
   if(!APCheck(start,timeout,cancelled,error))return nil;
   node=APOpen(node,parts[i],i+1<parts.count,base->initial.st_dev,error);if(!node)return nil;[nodes addObject:node];
  }
  if(node->initial.st_size<0||node->initial.st_size>8192||total+(NSUInteger)node->initial.st_size>32768){APFail(error,@"project_output_limit");return nil;}
  NSMutableData *bytes=[NSMutableData data];unsigned char chunk[4096];
  while(YES){
   if(!APCheck(start,timeout,cancelled,error))return nil;
   ssize_t count=read(node.fd,chunk,MIN(sizeof(chunk),8193-bytes.length));
   if(count<0){if(errno==EINTR)continue;APFail(error,@"project_access_unavailable");return nil;}
   if(count==0)break;[bytes appendBytes:chunk length:(NSUInteger)count];
   if(bytes.length>8192||total+bytes.length>32768){APFail(error,@"project_output_limit");return nil;}
  }
  if(!APCheck(start,timeout,cancelled,error))return nil;
  if(!APStillBound(node)||bytes.length!=(NSUInteger)node->initial.st_size){APFail(error,@"project_changed_during_read");return nil;}
  // Foundation can strip a UTF-8 BOM; restore it only on an exact suffix
  // match, then verify round-trip bytes. Preserve every byte
  // so sha256(text UTF8) is exactly the recorded source hash.
  NSString *text=CFBridgingRelease(CFStringCreateWithBytes(kCFAllocatorDefault,bytes.bytes,(CFIndex)bytes.length,kCFStringEncodingUTF8,false));
  if(bytes.length>=3&&memcmp(bytes.bytes,"\xef\xbb\xbf",3)==0&&[[text dataUsingEncoding:NSUTF8StringEncoding] isEqual:[bytes subdataWithRange:NSMakeRange(3,bytes.length-3)]])text=[@"\uFEFF" stringByAppendingString:text];
  if(!text||(bytes.length&&memchr(bytes.bytes,0,bytes.length)!=NULL)||![[text dataUsingEncoding:NSUTF8StringEncoding] isEqual:bytes]){APFail(error,@"project_invalid_utf8");return nil;}
  total+=bytes.length;[files addObject:@{@"path":path,@"bytes":@(bytes.length),@"sha256":APHash(bytes),@"text":text}];
 }
 // Recheck earlier files and every traversed parent before releasing descriptors.
 if(!APCheck(start,timeout,cancelled,error))return nil;
 for(APNode *node in nodes)if(!APStillBound(node)){APFail(error,@"project_changed_during_read");return nil;}
 NSISO8601DateFormatter *clock=[NSISO8601DateFormatter new];clock.formatOptions=NSISO8601DateFormatWithInternetDateTime|NSISO8601DateFormatWithFractionalSeconds;
 NSDictionary *result=@{@"schema":@1,@"profile":APExporterProfile,@"selection_digest":normalized.selectionDigest,@"observed_at":[clock stringFromDate:observed],@"completed_at":[clock stringFromDate:[NSDate date]],@"files":files,@"coverage_complete":@YES};
 NSData *encoded=[NSJSONSerialization dataWithJSONObject:result options:NSJSONWritingSortedKeys|NSJSONWritingWithoutEscapingSlashes error:NULL];
 if(!encoded||encoded.length>65536){APFail(error,@"project_output_limit");return nil;}
 if(!APCheck(start,timeout,cancelled,error))return nil;
 return result;
}
