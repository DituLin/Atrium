#import "../Sources/APCompanionClient.h"
#include <stdio.h>
#include <unistd.h>
#define CHECK(...) do{if(!(__VA_ARGS__)){fprintf(stderr,"FAIL line %d\n",__LINE__);return 1;}}while(0)
int main(){@autoreleasepool{char path[]="/private/tmp/atrium-client-state-XXXXXX";CHECK(mkdtemp(path)!=NULL);NSURL *dir=[NSURL fileURLWithPath:[NSString stringWithUTF8String:path] isDirectory:YES];APSelection *s=APCreateSelection(@[@"README.md"],NULL);NSDictionary *p=@{@"schema":@1,@"endpoint":@"https://127.0.0.1:34567",@"server_cert_sha256":[@"b" stringByPaddingToLength:64 withString:@"b" startingAtIndex:0],@"companion_id":@"synthetic-peer",@"project_id":@"synthetic-project",@"token":[@"a" stringByPaddingToLength:64 withString:@"a" startingAtIndex:0],@"paths":s.paths,@"selection_digest":s.selectionDigest,@"grant_generation":@2,@"sequence":@0};
 __block int calls=0;__block NSDictionary *original=nil;__block BOOL equalReplay=NO;
 APCompanionTransport transport=^NSData *(NSDictionary *pair,NSString *route,NSDictionary *body,BOOL(^cancelled)(void),NSError **error){calls++;if(calls==1){original=[body copy];APClientFail(error,@"project_http_unavailable");return nil;}equalReplay=[original isEqual:body];NSDictionary *g=@{@"project_id":pair[@"project_id"],@"companion_id":pair[@"companion_id"],@"profile":APExporterProfile,@"selection_digest":pair[@"selection_digest"],@"state":body[@"state"],@"generation":@([body[@"expected_generation"] longLongValue]+1),@"sequence":body[@"sequence"],@"updated_at":APClientTimestamp(NSDate.date)};return APClientJSON(@{@"schema":@1,@"grant":g},error);};
 NSError *error=nil;APCompanionClient *client=[[APCompanionClient alloc] initWithStorage:dir transport:transport error:&error];CHECK(client!=nil);CHECK([client importPairing:APClientJSON(p,NULL) error:&error]);CHECK([client setDesiredState:@"active" error:&error]==NO);CHECK([client setDesiredState:@"paused" error:&error]);[client tick];CHECK(calls==1);CHECK([client.status[@"pending"] boolValue]);
 client=[[APCompanionClient alloc] initWithStorage:dir transport:transport error:&error];CHECK(client!=nil);[client tick];CHECK(calls==2);CHECK(equalReplay);CHECK([client.status[@"confirmed_state"] isEqual:@"paused"]);CHECK(![client.status[@"pending"] boolValue]);CHECK([client.status[@"generation"] intValue]==3);CHECK([client.status[@"sequence"] intValue]==1);
 CHECK([client setDesiredState:@"revoked" error:&error]);[client tick];CHECK([client.status[@"confirmed_state"] isEqual:@"revoked"]);CHECK([client.status[@"generation"] intValue]==4);CHECK([client.status[@"sequence"] intValue]==2);
 // Explicit local forget recovers a rotated token / permanently unknown grant.
 CHECK([client importPairing:APClientJSON(p,NULL) error:&error]);CHECK([client setDesiredState:@"paused" error:&error]);
 APCompanionTransport offline=^NSData *(NSDictionary *pair,NSString *route,NSDictionary *body,BOOL(^cancelled)(void),NSError **e){APClientFail(e,@"project_http_unauthorized");return nil;};
 client=[[APCompanionClient alloc] initWithStorage:dir transport:offline error:&error];[client tick];CHECK([client.status[@"pending"] boolValue]);
 CHECK([client forgetLocalPairing:&error]);CHECK(![client.status[@"paired"] boolValue]);
 client=[[APCompanionClient alloc] initWithStorage:dir transport:offline error:&error];CHECK(client!=nil);CHECK(![client.status[@"paired"] boolValue]);
 CHECK([client importPairing:APClientJSON(p,NULL) error:&error]);CHECK([client.status[@"desired_state"] isEqual:@"needs_selection"]);CHECK([client setDesiredState:@"active" error:&error]==NO);
 CHECK([client forgetLocalPairing:&error]);
 __block APCompanionClient *lateClient=nil;
 APCompanionTransport late=^NSData *(NSDictionary *pair,NSString *route,NSDictionary *body,BOOL(^cancelled)(void),NSError **e){[lateClient forgetLocalPairing:NULL];NSDictionary *g=@{@"project_id":pair[@"project_id"],@"companion_id":pair[@"companion_id"],@"profile":APExporterProfile,@"selection_digest":pair[@"selection_digest"],@"state":body[@"state"],@"generation":@([body[@"expected_generation"] longLongValue]+1),@"sequence":body[@"sequence"],@"updated_at":APClientTimestamp(NSDate.date)};return APClientJSON(@{@"schema":@1,@"grant":g},e);};
 lateClient=[[APCompanionClient alloc] initWithStorage:dir transport:late error:&error];CHECK([lateClient importPairing:APClientJSON(p,NULL) error:&error]);CHECK([lateClient setDesiredState:@"paused" error:&error]);[lateClient tick];CHECK(![lateClient.status[@"paired"] boolValue]);
 client=[[APCompanionClient alloc] initWithStorage:dir transport:offline error:&error];CHECK(![client.status[@"paired"] boolValue]);
 // Invalid or pre-TLS state must stop reads but keep explicit local reset usable.
 CHECK(APWritePrivateFile(dir,@"state.json",[@"{invalid" dataUsingEncoding:NSUTF8StringEncoding],NULL));
 __block int unexpected=0;
 APCompanionTransport never=^NSData *(NSDictionary *pair,NSString *route,NSDictionary *body,BOOL(^cancelled)(void),NSError **e){unexpected++;return nil;};
 client=[[APCompanionClient alloc] initWithStorage:dir transport:never error:&error];CHECK(client!=nil);CHECK([client.status[@"storage_failed"] boolValue]);[client tick];CHECK(unexpected==0);CHECK(![client importPairing:APClientJSON(p,NULL) error:&error]);CHECK([client forgetLocalPairing:&error]);CHECK([client importPairing:APClientJSON(p,NULL) error:&error]);CHECK([client.status[@"desired_state"] isEqual:@"needs_selection"]);
 [[NSFileManager defaultManager] removeItemAtURL:dir error:NULL];puts("{\"status\":\"passed\",\"durable_unknown_grant_replay\":true}");return 0;}}
