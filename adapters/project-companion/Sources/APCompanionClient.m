#import "APCompanionClient.h"
#include <sys/stat.h>
#include <unistd.h>
@interface APCompanionClient ()
@property(strong) NSURL *directory;
@property(copy) APCompanionTransport transport;
@property(strong) NSMutableDictionary *saved;
@property(copy) NSString *lastCode;
@property uint64_t epoch;
@property BOOL storageFailed;
@property(strong) NSDate *lastRenew;
@end
@implementation APCompanionClient
- (BOOL)persist:(NSError **)error {
 NSData *raw=APClientJSON(self.saved,error);
 if(!raw||!APWritePrivateFile(self.directory,@"state.json",raw,error)){self.storageFailed=YES;self.epoch++;self.lastCode=@"project_private_write_failed";return NO;}return YES;
}
- (instancetype)initWithStorage:(NSURL *)directory transport:(APCompanionTransport)transport error:(NSError **)error {
 if(!(self=[super init]))return nil;_directory=directory;_lastCode=@"needs_pairing";_epoch=1;
 if(transport)_transport=[transport copy];else _transport=^NSData *(NSDictionary *p,NSString *r,NSDictionary *b,BOOL(^c)(void),NSError **e){return APPostCompanion(p,r,b,c,e);};
 NSURL *file=[directory URLByAppendingPathComponent:@"state.json"];
 if([[NSFileManager defaultManager] fileExistsAtPath:file.path]){
  NSData *raw=APReadPrivateFile(file,131072,error);NSDictionary *state=raw?APStrictJSON(raw,131072,error):nil;
  if(APClientKeys(state,@[@"schema",@"forgotten"],@[])&&APClientInteger(state[@"schema"],1)&&[state[@"schema"] isEqual:@1]&&CFGetTypeID((__bridge CFTypeRef)state[@"forgotten"])==CFBooleanGetTypeID()&&[state[@"forgotten"] boolValue]){_lastCode=@"local_pairing_forgotten_daemon_revoke_unconfirmed";return self;}
  if(!APClientKeys(state,@[@"schema",@"pairing",@"generation",@"sequence",@"desired_state",@"confirmed_state",@"requires_update"],@[@"pending_grant",@"root_identity"])||!APClientInteger(state[@"schema"],1)||![state[@"schema"] isEqual:@1]||!APDecodePairing(APClientJSON(state[@"pairing"],NULL),NULL)||!APClientInteger(state[@"generation"],1)||!APClientInteger(state[@"sequence"],0)||![@[@"active",@"paused",@"revoked",@"needs_selection"] containsObject:state[@"desired_state"]]||![@[@"active",@"paused",@"revoked",@"needs_selection"] containsObject:state[@"confirmed_state"]]||CFGetTypeID((__bridge CFTypeRef)state[@"requires_update"])!=CFBooleanGetTypeID()) {APClientFail(error,@"project_private_state_invalid");_storageFailed=YES;_lastCode=@"project_private_state_invalid_explicit_forget_required";return self;}
  NSDictionary *pending=state[@"pending_grant"];
  if(pending&&(!APClientKeys(pending,@[@"schema",@"project_id",@"selection_digest",@"state",@"sequence",@"expected_generation"],@[])||!APClientInteger(pending[@"schema"],1)||![pending[@"schema"] isEqual:@1]||![pending[@"project_id"] isEqual:state[@"pairing"][@"project_id"]]||![pending[@"selection_digest"] isEqual:state[@"pairing"][@"selection_digest"]]||!APClientInteger(pending[@"sequence"],1)||[pending[@"sequence"] longLongValue]!=[state[@"sequence"] longLongValue]+1||!APClientInteger(pending[@"expected_generation"],1)||![pending[@"expected_generation"] isEqual:state[@"generation"]]||![@[@"active",@"paused",@"revoked",@"needs_selection"] containsObject:pending[@"state"]])){APClientFail(error,@"project_private_state_invalid");_storageFailed=YES;_lastCode=@"project_private_state_invalid_explicit_forget_required";return self;}
  NSDictionary *identity=state[@"root_identity"];if(identity&&(!APClientKeys(identity,@[@"device",@"inode"],@[])||![identity[@"device"] isKindOfClass:NSString.class]||![identity[@"inode"] isKindOfClass:NSString.class])){APClientFail(error,@"project_private_state_invalid");_storageFailed=YES;_lastCode=@"project_private_state_invalid_explicit_forget_required";return self;}
  _saved=[state mutableCopy];_lastCode=@"restored_local_state_not_yet_connected";
 }
 return self;
}
- (NSDictionary *)status {@synchronized(self){if(!self.saved)return @{@"paired":@NO,@"code":self.lastCode,@"storage_failed":@(self.storageFailed)};return @{@"paired":@YES,@"project_id":self.saved[@"pairing"][@"project_id"],@"paths":self.saved[@"pairing"][@"paths"],@"selection_digest":self.saved[@"pairing"][@"selection_digest"],@"desired_state":self.saved[@"desired_state"],@"confirmed_state":self.saved[@"confirmed_state"],@"generation":self.saved[@"generation"],@"sequence":self.saved[@"sequence"],@"pending":@(self.saved[@"pending_grant"]!=nil||[self.saved[@"requires_update"] boolValue]),@"code":self.lastCode,@"storage_failed":@(self.storageFailed)};}}
- (BOOL)importPairing:(NSData *)data error:(NSError **)error {@synchronized(self){
 if(self.storageFailed)return APClientFail(error,@"project_private_state_invalid_explicit_forget_required");
 NSDictionary *pair=APDecodePairing(data,error);if(!pair)return NO;
 if(self.saved&&(![self.saved[@"confirmed_state"] isEqual:@"revoked"]||self.saved[@"pending_grant"]||[self.saved[@"requires_update"] boolValue]))return APClientFail(error,@"project_pairing_already_imported");
 self.epoch++;self.saved=[@{@"schema":@1,@"pairing":pair,@"generation":pair[@"grant_generation"],@"sequence":pair[@"sequence"],@"desired_state":@"needs_selection",@"confirmed_state":@"needs_selection",@"requires_update":@NO} mutableCopy];self.lastRenew=nil;
 [[NSFileManager defaultManager] removeItemAtURL:[self.directory URLByAppendingPathComponent:@"bookmark.bin"] error:NULL];
 if(![self persist:error])return NO;self.lastCode=@"pairing_imported_select_explicit_directory";return YES;
}}
- (BOOL)selectRoot:(NSURL *)root error:(NSError **)error {@synchronized(self){
 if(!self.saved||self.storageFailed||self.saved[@"pending_grant"]||!root.isFileURL)return APClientFail(error,@"project_selection_unavailable");
 BOOL started=[root startAccessingSecurityScopedResource];
 @try {struct stat info;if(lstat(root.path.fileSystemRepresentation,&info)!=0||!S_ISDIR(info.st_mode))return APClientFail(error,@"project_path_unsafe");
 NSData *bookmark=[root bookmarkDataWithOptions:NSURLBookmarkCreationWithSecurityScope|NSURLBookmarkCreationSecurityScopeAllowOnlyReadAccess includingResourceValuesForKeys:nil relativeToURL:nil error:NULL];
 if(!bookmark||bookmark.length>65536||!APWritePrivateFile(self.directory,@"bookmark.bin",bookmark,error))return APClientFail(error,@"project_selection_unavailable");
 self.saved[@"root_identity"]=@{@"device":[NSString stringWithFormat:@"%llu",(unsigned long long)info.st_dev],@"inode":[NSString stringWithFormat:@"%llu",(unsigned long long)info.st_ino]};self.saved[@"desired_state"]=@"active";self.saved[@"requires_update"]=@YES;self.epoch++;self.lastRenew=nil;
 if(![self persist:error])return NO;self.lastCode=@"local_selection_saved_waiting_daemon_ack";return YES;
 }@finally{if(started)[root stopAccessingSecurityScopedResource];}
}}
- (BOOL)setDesiredState:(NSString *)state error:(NSError **)error {@synchronized(self){
 if(!self.saved||self.storageFailed||![@[@"active",@"paused",@"revoked",@"needs_selection"] containsObject:state])return APClientFail(error,@"project_input_invalid");
 if([state isEqual:@"active"]&&(!self.saved[@"root_identity"]||![[NSFileManager defaultManager] fileExistsAtPath:[self.directory URLByAppendingPathComponent:@"bookmark.bin"].path]))return APClientFail(error,@"project_selection_unavailable");
 self.epoch++;self.saved[@"desired_state"]=state;self.saved[@"requires_update"]=@YES;self.lastRenew=nil;
 if([state isEqual:@"revoked"]||[state isEqual:@"needs_selection"]){[self.saved removeObjectForKey:@"root_identity"];[[NSFileManager defaultManager] removeItemAtURL:[self.directory URLByAppendingPathComponent:@"bookmark.bin"] error:NULL];}
 if(![self persist:error])return NO;self.lastCode=[state isEqual:@"active"]?@"resume_waiting_daemon_ack":@"local_reads_stopped_waiting_daemon_ack";return YES;
}}
- (BOOL)stillActive:(uint64_t)epoch {@synchronized(self){return !self.storageFailed&&self.epoch==epoch&&[self.saved[@"desired_state"] isEqual:@"active"]&&[self.saved[@"confirmed_state"] isEqual:@"active"]&&!self.saved[@"pending_grant"]&&![self.saved[@"requires_update"] boolValue];}}
- (void)record:(NSString *)code {@synchronized(self){self.lastCode=code;}}
- (BOOL)forgetLocalPairing:(NSError **)error {@synchronized(self){
 self.epoch++;self.lastRenew=nil;
 NSData *tombstone=APClientJSON(@{@"schema":@1,@"forgotten":@YES},error);
 if(!APWritePrivateFile(self.directory,@"state.json",tombstone,error)){self.storageFailed=YES;self.lastCode=@"project_private_write_failed";return NO;}
 self.saved=nil;self.storageFailed=NO;
 NSURL *bookmark=[self.directory URLByAppendingPathComponent:@"bookmark.bin"];
 BOOL removed=![[NSFileManager defaultManager] fileExistsAtPath:bookmark.path]||[[NSFileManager defaultManager] removeItemAtURL:bookmark error:NULL];
 self.lastCode=removed?@"local_pairing_forgotten_daemon_revoke_unconfirmed":@"local_pairing_forgotten_bookmark_cleanup_failed";return YES;
}}
- (void)tick {
 NSDictionary *pair,*pending;NSNumber *generation,*sequence;uint64_t epoch;NSDate *lastRenew;
 @synchronized(self){
  if(!self.saved||self.storageFailed)return;pair=self.saved[@"pairing"];
  if(!self.saved[@"pending_grant"]&&[self.saved[@"requires_update"] boolValue]){
   int64_t next=[self.saved[@"sequence"] longLongValue]+1;if(next>9007199254740991LL){self.storageFailed=YES;self.lastCode=@"project_counter_exhausted";return;}
   self.saved[@"pending_grant"]=@{@"schema":@1,@"project_id":pair[@"project_id"],@"selection_digest":pair[@"selection_digest"],@"state":self.saved[@"desired_state"],@"sequence":@(next),@"expected_generation":self.saved[@"generation"]};self.saved[@"requires_update"]=@NO;if(![self persist:NULL])return;
  }
  pending=self.saved[@"pending_grant"];generation=self.saved[@"generation"];sequence=self.saved[@"sequence"];epoch=self.epoch;lastRenew=self.lastRenew;
 }
 NSError *error=nil;
 if(pending){
  NSData *raw=self.transport(pair,@"grant",pending,^BOOL{return NO;},&error);NSDictionary *g=raw?APDecodeGrant(raw,pair,&error):nil;
  if(!g){[self record:APClientError(error)];return;}
  if(![g[@"state"] isEqual:pending[@"state"]]||![g[@"sequence"] isEqual:pending[@"sequence"]]||[g[@"generation"] longLongValue]!=[pending[@"expected_generation"] longLongValue]+1){[self record:@"project_grant_ack_invalid"];return;}
  @synchronized(self){if(![self.saved[@"pending_grant"] isEqual:pending])return;self.saved[@"generation"]=g[@"generation"];self.saved[@"sequence"]=g[@"sequence"];self.saved[@"confirmed_state"]=g[@"state"];[self.saved removeObjectForKey:@"pending_grant"];if(![self.saved[@"desired_state"] isEqual:g[@"state"]])self.saved[@"requires_update"]=@YES;if(![self persist:NULL])return;self.lastCode=[g[@"state"] isEqual:@"revoked"]?@"daemon_revocation_acknowledged":@"daemon_grant_acknowledged";self.lastRenew=nil;}
  return;
 }
 if(![self stillActive:epoch])return;
 NSDictionary *identity=@{@"schema":@1,@"project_id":pair[@"project_id"],@"grant_generation":generation,@"selection_digest":pair[@"selection_digest"]};
 BOOL(^cancelled)(void)=^BOOL{return ![self stillActive:epoch];};
 if(!lastRenew||[NSDate.date timeIntervalSinceDate:lastRenew]>=10){
  NSData *raw=self.transport(pair,@"renew",identity,cancelled,&error);NSDictionary *g=raw?APDecodeGrant(raw,pair,&error):nil;NSDate *until=g?APClientDate(g[@"connected_until"]):nil;
  if(!g||![g[@"state"] isEqual:@"active"]||![g[@"generation"] isEqual:generation]||![g[@"sequence"] isEqual:sequence]||!until||[until timeIntervalSinceNow]<=0||[until timeIntervalSinceNow]>35){[self record:error?APClientError(error):@"project_grant_ack_invalid"];return;}
  if(cancelled())return;self.lastRenew=NSDate.date;
 }
 NSData *raw=self.transport(pair,@"poll",identity,cancelled,&error);NSDictionary *request=raw?APDecodePoll(raw,pair,generation,NSDate.date,&error):nil;
 if(!request){[self record:error?APClientError(error):@"connected_waiting_for_selected_file_request"];return;}
 if(cancelled())return;
 NSDate *observed=NSDate.date;NSDictionary *result=nil;NSString *failure=nil;
 NSData *bookmark=APReadPrivateFile([self.directory URLByAppendingPathComponent:@"bookmark.bin"],65536,NULL);BOOL stale=NO;NSURL *root=bookmark?[NSURL URLByResolvingBookmarkData:bookmark options:NSURLBookmarkResolutionWithSecurityScope|NSURLBookmarkResolutionWithoutUI relativeToURL:nil bookmarkDataIsStale:&stale error:NULL]:nil;
 if(!root||stale)failure=@"project_selection_stale";
 else if(![root startAccessingSecurityScopedResource])failure=@"project_access_unavailable";
 else {@try {
  NSDictionary *rootIdentity;@synchronized(self){rootIdentity=self.saved[@"root_identity"];}
  struct stat st;BOOL same=lstat(root.path.fileSystemRepresentation,&st)==0&&S_ISDIR(st.st_mode)&&[rootIdentity[@"device"] isEqual:[NSString stringWithFormat:@"%llu",(unsigned long long)st.st_dev]]&&[rootIdentity[@"inode"] isEqual:[NSString stringWithFormat:@"%llu",(unsigned long long)st.st_ino]];
  if(!same)failure=@"project_scope_mismatch";
  else {NSTimeInterval remaining=[APClientDate(request[@"deadline_at"]) timeIntervalSinceNow];if(remaining<=0)failure=@"project_deadline_exceeded";else{NSError *exportError=nil;result=APExportDirectory(root,APCreateSelection(pair[@"paths"],NULL),MIN(remaining,15),cancelled,&exportError);if(!result)failure=APErrorCode(exportError);}}
 }@finally{[root stopAccessingSecurityScopedResource];}}
 if(cancelled())return;
 if([APClientDate(request[@"deadline_at"]) timeIntervalSinceNow]<=0){[self record:@"project_request_stale"];return;}
 NSMutableDictionary *response=[request mutableCopy];[response removeObjectForKey:@"operation"];[response removeObjectForKey:@"deadline_at"];
 if(result){[response addEntriesFromDictionary:result];response[@"outcome"]=@"succeeded";}
 else {response[@"profile"]=APExporterProfile;response[@"observed_at"]=APClientTimestamp(observed);response[@"completed_at"]=APClientTimestamp(NSDate.date);response[@"files"]=@[];response[@"coverage_complete"]=@NO;response[@"outcome"]=@"failed";response[@"error_code"]=failure?:@"project_access_unavailable";}
 // The protocol envelope also counts against the response bound.
 if(!APClientJSON(response,NULL)){response[@"files"]=@[];response[@"coverage_complete"]=@NO;response[@"outcome"]=@"failed";response[@"error_code"]=@"project_output_limit";result=nil;}
 raw=self.transport(pair,@"response",response,cancelled,&error);
 if(!raw||!APDecodeAccepted(raw,&error)){[self record:error?APClientError(error):@"project_response_ack_invalid"];return;}
 [self record:result?@"selected_file_response_accepted":@"selected_file_failure_accepted"];
 if([failure isEqual:@"project_selection_stale"]||[failure isEqual:@"project_scope_mismatch"])[self setDesiredState:@"needs_selection" error:NULL];
}
@end
