#import "../Sources/APClientProtocol.h"
#include <stdio.h>
static int assertions;
#define CHECK(...) do{assertions++;if(!(__VA_ARGS__)){fprintf(stderr,"FAIL line %d: %s\n",__LINE__,#__VA_ARGS__);return 1;}}while(0)
static NSData *raw(id value){return [NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingSortedKeys error:NULL];}
int main(){@autoreleasepool{
 NSError *error=nil;APSelection *selection=APCreateSelection(@[@"README.md"],&error);
 NSDictionary *pair=@{@"schema":@1,@"endpoint":@"https://127.0.0.1:34567",@"server_cert_sha256":[@"b" stringByPaddingToLength:64 withString:@"b" startingAtIndex:0],@"companion_id":@"synthetic-peer",@"project_id":@"synthetic-project",@"token":[@"a" stringByPaddingToLength:64 withString:@"a" startingAtIndex:0],@"paths":selection.paths,@"selection_digest":selection.selectionDigest,@"grant_generation":@2,@"sequence":@0};
 CHECK(APDecodePairing(raw(pair),&error)!=nil);
 for(NSString *bad in @[@"{\"a\":1,\"a\":2}",@"{\"a\":{\"b\":1,\"b\":2}}",@"{\"\\u0061\":1,\"a\":2}",@"{\"x\":\"\\ud800\"}",@"{} true"]){CHECK(APStrictJSON([bad dataUsingEncoding:NSUTF8StringEncoding],16384,&error)==nil);}
 for(NSString *endpoint in @[@"http://127.0.0.1:12",@"https://localhost:12",@"https://127.0.0.1:12/",@"https://127.0.0.1:12?x=1",@"https://127.0.0.1:12#x",@"https://127.0.0.1:0",@"https://user@127.0.0.1:12",@"https://127.1:12",@"https://[::1]:12",@"https://127.0.0.1:99999"]){NSMutableDictionary *p=[pair mutableCopy];p[@"endpoint"]=endpoint;CHECK(APDecodePairing(raw(p),&error)==nil);}
 for(id pin in @[@"",@"abc",@"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",[NSNull null],@1]){NSMutableDictionary *bad=[pair mutableCopy];bad[@"server_cert_sha256"]=pin;CHECK(APDecodePairing(raw(bad),&error)==nil);}
 NSMutableDictionary *noPin=[pair mutableCopy];[noPin removeObjectForKey:@"server_cert_sha256"];CHECK(APDecodePairing(raw(noPin),&error)==nil);
 for(id bad in @[@0,@(-1),@YES,@1.5,[NSNull null],@"2"]){NSMutableDictionary *p=[pair mutableCopy];p[@"grant_generation"]=bad;CHECK(APDecodePairing(raw(p),&error)==nil);}
 NSMutableDictionary *newlinePair=[pair mutableCopy];newlinePair[@"token"]=[pair[@"token"] stringByAppendingString:@"\n"];CHECK(APDecodePairing(raw(newlinePair),&error)==nil);
 NSMutableDictionary *p=[pair mutableCopy];p[@"extra"]=@"no";CHECK(APDecodePairing(raw(p),&error)==nil);[p removeObjectForKey:@"extra"];[p removeObjectForKey:@"sequence"];CHECK(APDecodePairing(raw(p),&error)==nil);
 p=[pair mutableCopy];p[@"selection_digest"]=p[@"token"];CHECK(APDecodePairing(raw(p),&error)==nil);
 NSDictionary *grant=@{@"schema":@1,@"grant":@{@"project_id":pair[@"project_id"],@"companion_id":pair[@"companion_id"],@"profile":APExporterProfile,@"selection_digest":selection.selectionDigest,@"state":@"active",@"generation":@3,@"sequence":@1,@"connected_until":@"2026-11-07T23:00:30Z",@"updated_at":@"2026-11-07T23:00:00Z"}};
 CHECK(APDecodeGrant(raw(grant),pair,&error)!=nil);
 NSDate *now=APClientDate(@"2026-11-07T23:00:00Z");CHECK(now!=nil);
 NSDictionary *request=@{@"schema":@1,@"instance_id":pair[@"token"],@"request_id":pair[@"token"],@"task_id":@"task-1",@"run_id":@"run-1",@"project_id":pair[@"project_id"],@"grant_generation":@3,@"operation":@"snapshot",@"selection_digest":selection.selectionDigest,@"deadline_at":@"2026-11-07T23:00:15Z"};
 CHECK(APDecodePoll(raw(@{@"schema":@1,@"request":request}),pair,@3,now,&error)!=nil);
 CHECK(APDecodePoll(raw(@{@"schema":@1,@"request":request}),pair,@4,now,&error)==nil);
 CHECK(APDecodePoll(raw(@{@"schema":@1,@"request":request}),pair,@3,[now dateByAddingTimeInterval:16],&error)==nil);
 error=nil;CHECK(APDecodePoll(raw(@{@"schema":@1,@"request":[NSNull null]}),pair,@3,now,&error)==nil);CHECK(error==nil);
 CHECK(APDecodeAccepted(raw(@{@"schema":@1,@"accepted":@YES}),&error));CHECK(!APDecodeAccepted(raw(@{@"schema":@YES,@"accepted":@YES}),&error));CHECK(!APDecodeAccepted(raw(@{@"schema":@1,@"accepted":@1}),&error));
 printf("{\"status\":\"passed\",\"protocol_assertions\":%d}\n",assertions);return 0;
}}
