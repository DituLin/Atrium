#import "APClientIO.h"
#import <Security/Security.h>
#import <CommonCrypto/CommonDigest.h>
#include <math.h>
#include <sys/stat.h>
#include <fcntl.h>
#include <unistd.h>
#include <errno.h>
static BOOL privateRegular(struct stat s){return S_ISREG(s.st_mode)&&(s.st_mode&0777)==0600&&s.st_uid==geteuid()&&s.st_nlink==1;}
NSData *APReadPrivateFile(NSURL *url,NSUInteger maximum,NSError **error){
 if(error)*error=nil;if(!url.isFileURL||maximum<1||maximum>131072){APClientFail(error,@"project_private_file_invalid");return nil;}
 int fd=open(url.path.fileSystemRepresentation,O_RDONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC);if(fd<0){APClientFail(error,@"project_private_file_unavailable");return nil;}
 struct stat before,after;NSMutableData *bytes=[NSMutableData data];BOOL ok=fstat(fd,&before)==0&&privateRegular(before)&&before.st_size>=0&&(uint64_t)before.st_size<=maximum;
 unsigned char buffer[4096];while(ok){ssize_t n=read(fd,buffer,MIN(sizeof(buffer),maximum+1-bytes.length));if(n<0){if(errno==EINTR)continue;ok=NO;break;}if(n==0)break;[bytes appendBytes:buffer length:(NSUInteger)n];if(bytes.length>maximum){ok=NO;break;}}
 ok=ok&&fstat(fd,&after)==0&&privateRegular(after)&&before.st_dev==after.st_dev&&before.st_ino==after.st_ino&&before.st_size==after.st_size&&bytes.length==(NSUInteger)before.st_size&&before.st_mtimespec.tv_sec==after.st_mtimespec.tv_sec&&before.st_mtimespec.tv_nsec==after.st_mtimespec.tv_nsec&&before.st_ctimespec.tv_sec==after.st_ctimespec.tv_sec&&before.st_ctimespec.tv_nsec==after.st_ctimespec.tv_nsec;close(fd);
 if(!ok){APClientFail(error,@"project_private_file_invalid");return nil;}return bytes;
}
BOOL APWritePrivateFile(NSURL *directory,NSString *name,NSData *data,NSError **error){
 if(error)*error=nil;if(![name isKindOfClass:NSString.class]||name.length==0)return APClientFail(error,@"project_private_file_invalid");NSRange valid=[name rangeOfString:@"^[a-z][a-z0-9.-]{0,63}$" options:NSRegularExpressionSearch];if(!directory.isFileURL||valid.location!=0||valid.length!=name.length||![data isKindOfClass:NSData.class]||data.length>131072)return APClientFail(error,@"project_private_file_invalid");
 int root=open(directory.path.fileSystemRepresentation,O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC);if(root<0)return APClientFail(error,@"project_private_file_unavailable");struct stat info;BOOL ok=fstat(root,&info)==0&&S_ISDIR(info.st_mode)&&(info.st_mode&0777)==0700&&info.st_uid==geteuid();
 struct stat old;if(ok&&fstatat(root,name.fileSystemRepresentation,&old,AT_SYMLINK_NOFOLLOW)==0)ok=privateRegular(old);else if(ok&&errno!=ENOENT)ok=NO;
 NSString *temp=[NSString stringWithFormat:@".write-%08x-%08x",arc4random(),arc4random()];int fd=-1;if(ok){fd=openat(root,temp.fileSystemRepresentation,O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW|O_CLOEXEC,0600);ok=fd>=0;}
 NSUInteger offset=0;while(ok&&offset<data.length){ssize_t n=write(fd,(const char *)data.bytes+offset,data.length-offset);if(n<0&&errno==EINTR)continue;if(n<=0){ok=NO;break;}offset+=(NSUInteger)n;}
 if(ok)ok=fchmod(fd,0600)==0&&fsync(fd)==0;if(fd>=0)close(fd);
 if(ok)ok=renameat(root,temp.fileSystemRepresentation,root,name.fileSystemRepresentation)==0&&fsync(root)==0;
 if(!ok)unlinkat(root,temp.fileSystemRepresentation,0);close(root);return ok?YES:APClientFail(error,@"project_private_write_failed");
}
// A leaf pin is an explicit local trust anchor, never a general trust exception.
// Security's nonlocalized property keys distinguish an IP SAN from a DNS literal.
static BOOL APPinnedServerTrust(SecTrustRef presented,NSString *pin){
 if(!presented)return NO;
 NSArray *chain=CFBridgingRelease(SecTrustCopyCertificateChain(presented));
 if(chain.count<1||chain.count>8)return NO;
 SecCertificateRef leaf=(__bridge SecCertificateRef)chain[0];
 NSData *der=CFBridgingRelease(SecCertificateCopyData(leaf));
 if(!der||der.length==0||der.length>16384)return NO;
 unsigned char hash[CC_SHA256_DIGEST_LENGTH];CC_SHA256(der.bytes,(CC_LONG)der.length,hash);
 NSMutableString *actual=[NSMutableString stringWithCapacity:64];for(int i=0;i<CC_SHA256_DIGEST_LENGTH;i++)[actual appendFormat:@"%02x",hash[i]];
 if(![actual isEqual:pin])return NO;
 NSDictionary *values=CFBridgingRelease(SecCertificateCopyValues(leaf,(__bridge CFArrayRef)@[(id)kSecOIDSubjectAltName,(id)kSecOIDX509V1ValidityNotBefore,(id)kSecOIDX509V1ValidityNotAfter],NULL));
 id begin=values[(id)kSecOIDX509V1ValidityNotBefore][(id)kSecPropertyKeyValue];
 id end=values[(id)kSecOIDX509V1ValidityNotAfter][(id)kSecPropertyKeyValue];
 if(![begin isKindOfClass:NSNumber.class]||![end isKindOfClass:NSNumber.class]||CFGetTypeID((__bridge CFTypeRef)begin)==CFBooleanGetTypeID()||CFGetTypeID((__bridge CFTypeRef)end)==CFBooleanGetTypeID())return NO;
 NSTimeInterval before=[begin doubleValue],after=[end doubleValue],now=NSDate.date.timeIntervalSinceReferenceDate;
 if(!isfinite(before)||!isfinite(after)||before>=after||now<before||now>=after)return NO;
 id names=values[(id)kSecOIDSubjectAltName][(id)kSecPropertyKeyValue];BOOL loopbackIP=NO;
 if(![names isKindOfClass:NSArray.class]||[names count]>64)return NO;
 for(id entry in names){if(![entry isKindOfClass:NSDictionary.class])return NO;
  if([entry[(id)kSecPropertyKeyLabel] isEqual:@"IP Address"]&&[entry[(id)kSecPropertyKeyType] isEqual:(id)kSecPropertyTypeString]&&[entry[(id)kSecPropertyKeyValue] isEqual:@"127.0.0.1"])loopbackIP=YES;
 }
 if(!loopbackIP)return NO;
 SecPolicyRef policy=SecPolicyCreateSSL(true,CFSTR("127.0.0.1"));SecTrustRef trust=NULL;
 OSStatus result=SecTrustCreateWithCertificates((__bridge CFArrayRef)@[(__bridge id)leaf],policy,&trust);CFRelease(policy);
 if(result!=errSecSuccess||!trust)return NO;
 BOOL ok=SecTrustSetAnchorCertificates(trust,(__bridge CFArrayRef)@[(__bridge id)leaf])==errSecSuccess&&SecTrustSetAnchorCertificatesOnly(trust,true)==errSecSuccess&&SecTrustSetNetworkFetchAllowed(trust,false)==errSecSuccess&&SecTrustEvaluateWithError(trust,NULL);
 CFRelease(trust);return ok;
}
@interface APHTTPReply:NSObject<NSURLSessionDataDelegate,NSURLSessionTaskDelegate>
@property(strong) NSMutableData *bytes;
@property(copy) NSString *failure;
@property(copy) NSString *serverPin;
@property NSInteger serverPort;
@property(strong) dispatch_semaphore_t done;
@end
@implementation APHTTPReply
- (instancetype)init{if((self=[super init])){_bytes=[NSMutableData data];_done=dispatch_semaphore_create(0);}return self;}
- (void)URLSession:(NSURLSession *)session task:(NSURLSessionTask *)task willPerformHTTPRedirection:(NSHTTPURLResponse *)response newRequest:(NSURLRequest *)request completionHandler:(void(^)(NSURLRequest *))completionHandler {self.failure=@"project_redirect_rejected";completionHandler(nil);}
- (void)handleChallenge:(NSURLAuthenticationChallenge *)challenge completionHandler:(void(^)(NSURLSessionAuthChallengeDisposition,NSURLCredential *))completionHandler {
 NSURLProtectionSpace *space=challenge.protectionSpace;
 if([space.authenticationMethod isEqual:NSURLAuthenticationMethodServerTrust]){
  if(!self.failure&&challenge.previousFailureCount==0&&[space.host isEqual:@"127.0.0.1"]&&[space.protocol isEqual:@"https"]&&space.port==self.serverPort&&APPinnedServerTrust(space.serverTrust,self.serverPin)){
   completionHandler(NSURLSessionAuthChallengeUseCredential,[NSURLCredential credentialForTrust:space.serverTrust]);return;
  }
  self.failure=@"project_tls_untrusted";
 }else self.failure=@"project_http_unauthorized";
 completionHandler(NSURLSessionAuthChallengeCancelAuthenticationChallenge,nil);
}
- (void)URLSession:(NSURLSession *)session didReceiveChallenge:(NSURLAuthenticationChallenge *)challenge completionHandler:(void(^)(NSURLSessionAuthChallengeDisposition,NSURLCredential *))completionHandler {[self handleChallenge:challenge completionHandler:completionHandler];}
- (void)URLSession:(NSURLSession *)session task:(NSURLSessionTask *)task didReceiveChallenge:(NSURLAuthenticationChallenge *)challenge completionHandler:(void(^)(NSURLSessionAuthChallengeDisposition,NSURLCredential *))completionHandler {[self handleChallenge:challenge completionHandler:completionHandler];}
- (void)URLSession:(NSURLSession *)session dataTask:(NSURLSessionDataTask *)task didReceiveResponse:(NSURLResponse *)response completionHandler:(void(^)(NSURLSessionResponseDisposition))completionHandler {
 if(self.failure){completionHandler(NSURLSessionResponseCancel);return;}
 NSInteger status=[(NSHTTPURLResponse *)response statusCode];
 if(status!=200)self.failure=status==409?@"project_scope_changed":(status==401?@"project_http_unauthorized":@"project_http_unavailable");
 if(response.expectedContentLength>65536)self.failure=@"project_output_limit";
 if(![response.MIMEType isEqual:@"application/json"])self.failure=@"project_protocol_invalid";
 completionHandler(self.failure?NSURLSessionResponseCancel:NSURLSessionResponseAllow);
}
- (void)URLSession:(NSURLSession *)session dataTask:(NSURLSessionDataTask *)task didReceiveData:(NSData *)data {if(self.bytes.length+data.length>65536){self.failure=@"project_output_limit";[task cancel];return;}[self.bytes appendData:data];}
- (void)URLSession:(NSURLSession *)session task:(NSURLSessionTask *)task didCompleteWithError:(NSError *)error {if(error&&!self.failure)self.failure=@"project_http_unavailable";dispatch_semaphore_signal(self.done);}
@end
NSData *APPostCompanion(NSDictionary *pairing,NSString *route,NSDictionary *body,BOOL(^cancelled)(void),NSError **error){
 if(error)*error=nil;
 if(![@[@"grant",@"renew",@"poll",@"response"] containsObject:route]||!APDecodePairing(APClientJSON(pairing,NULL),NULL)){APClientFail(error,@"project_pairing_invalid");return nil;}
 NSData *raw=APClientJSON(body,error);if(!raw)return nil;
 NSURL *url=[NSURL URLWithString:[pairing[@"endpoint"] stringByAppendingFormat:@"/api/project-companion/%@",route]];
 NSMutableURLRequest *request=[NSMutableURLRequest requestWithURL:url cachePolicy:NSURLRequestReloadIgnoringLocalCacheData timeoutInterval:5];request.HTTPMethod=@"POST";request.HTTPBody=raw;[request setValue:@"application/json" forHTTPHeaderField:@"Content-Type"];[request setValue:[@"Bearer " stringByAppendingString:pairing[@"token"]] forHTTPHeaderField:@"Authorization"];
 NSURLSessionConfiguration *configuration=NSURLSessionConfiguration.ephemeralSessionConfiguration;configuration.connectionProxyDictionary=@{};configuration.URLCache=nil;configuration.HTTPCookieStorage=nil;configuration.URLCredentialStorage=nil;configuration.HTTPShouldSetCookies=NO;configuration.timeoutIntervalForRequest=5;configuration.timeoutIntervalForResource=5;configuration.TLSMinimumSupportedProtocolVersion=tls_protocol_version_TLSv13;
 APHTTPReply *reply=[APHTTPReply new];reply.serverPin=pairing[@"server_cert_sha256"];reply.serverPort=url.port.integerValue;NSURLSession *session=[NSURLSession sessionWithConfiguration:configuration delegate:reply delegateQueue:nil];NSURLSessionDataTask *task=[session dataTaskWithRequest:request];[task resume];
 BOOL finished=NO;for(int i=0;i<60;i++){if(cancelled&&cancelled()){[task cancel];APClientFail(error,@"project_request_cancelled");break;}if(dispatch_semaphore_wait(reply.done,dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC))==0){finished=YES;break;}}
 [session invalidateAndCancel];
 if(!finished){if(!error||!*error)APClientFail(error,@"project_http_unavailable");return nil;}
 if(reply.failure){APClientFail(error,reply.failure);return nil;}return [reply.bytes copy];
}
