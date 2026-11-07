#import "APClientProtocol.h"
#include <string.h>
static NSString * const APClientDomain=@"AtriumProjectClient";
BOOL APClientFail(NSError **error,NSString *code){if(error)*error=[NSError errorWithDomain:APClientDomain code:1 userInfo:@{NSLocalizedDescriptionKey:code}];return NO;}
NSString *APClientError(NSError *error){return [error.domain isEqual:APClientDomain]?error.localizedDescription:@"project_protocol_invalid";}
@interface APJSONScanner:NSObject
@property(strong) NSData *data;
@property NSUInteger offset;
@property NSUInteger nodes;
- (BOOL)value:(NSUInteger)depth;
@end
@implementation APJSONScanner
- (void)space {const unsigned char *b=self.data.bytes;while(self.offset<self.data.length&&(b[self.offset]==' '||b[self.offset]=='\n'||b[self.offset]=='\r'||b[self.offset]=='\t'))self.offset++;}
- (NSString *)string {
 const unsigned char *b=self.data.bytes;NSUInteger begin=self.offset;if(begin>=self.data.length||b[self.offset++]!='"')return nil;
 BOOL end=NO;while(self.offset<self.data.length){unsigned char c=b[self.offset++];if(c<32)return nil;if(c=='"'){end=YES;break;}if(c=='\\'){if(self.offset>=self.data.length)return nil;self.offset++;}}
 if(!end)return nil;NSMutableData *wrapped=[NSMutableData dataWithBytes:"[" length:1];[wrapped appendData:[self.data subdataWithRange:NSMakeRange(begin,self.offset-begin)]];[wrapped appendBytes:"]" length:1];
 NSArray *decoded=[NSJSONSerialization JSONObjectWithData:wrapped options:0 error:NULL];if(![decoded isKindOfClass:NSArray.class]||decoded.count!=1||![decoded[0] isKindOfClass:NSString.class])return nil;NSString *s=decoded[0];if([s rangeOfString:[NSString stringWithFormat:@"%C",(unichar)0]].location!=NSNotFound)return nil;return s;
}
- (BOOL)value:(NSUInteger)depth {
 if(depth>16||++self.nodes>4096)return NO;[self space];const unsigned char *b=self.data.bytes;if(self.offset>=self.data.length)return NO;unsigned char c=b[self.offset];
 if(c=='"')return [self string]!=nil;
 if(c=='{'||c=='['){self.offset++;BOOL object=c=='{';unsigned char closing=object?'}':']';NSMutableSet *keys=[NSMutableSet set];[self space];if(self.offset<self.data.length&&b[self.offset]==closing){self.offset++;return YES;}
  while(self.offset<self.data.length){if(object){[self space];NSString *key=[self string];if(!key||[keys containsObject:key])return NO;[keys addObject:key];[self space];if(self.offset>=self.data.length||b[self.offset++]!=':')return NO;}
   if(![self value:depth+1])return NO;[self space];if(self.offset>=self.data.length)return NO;c=b[self.offset++];if(c==closing)return YES;if(c!=',')return NO;
  }return NO;
 }
 NSUInteger start=self.offset;while(self.offset<self.data.length&&!strchr(" \t\r\n,]}",b[self.offset]))self.offset++;return self.offset>start;
}
@end
id APStrictJSON(NSData *data,NSUInteger limit,NSError **error){
 if(error)*error=nil;if(![data isKindOfClass:NSData.class]||data.length==0||data.length>limit){APClientFail(error,@"project_protocol_invalid");return nil;}
 NSString *utf8=[[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];if(!utf8){APClientFail(error,@"project_protocol_invalid");return nil;}
 APJSONScanner *scanner=[APJSONScanner new];scanner.data=data;if(![scanner value:0]){APClientFail(error,@"project_protocol_invalid");return nil;}[scanner space];if(scanner.offset!=data.length){APClientFail(error,@"project_protocol_invalid");return nil;}
 id value=[NSJSONSerialization JSONObjectWithData:data options:NSJSONReadingFragmentsAllowed error:NULL];if(!value){APClientFail(error,@"project_protocol_invalid");return nil;}return value;
}
BOOL APClientKeys(NSDictionary *value,NSArray *required,NSArray *optional){if(![value isKindOfClass:NSDictionary.class])return NO;for(NSString *key in required)if(!value[key])return NO;for(id key in value)if(![required containsObject:key]&&![optional containsObject:key])return NO;return YES;}
BOOL APClientInteger(id value,int64_t minimum){return [value isKindOfClass:NSNumber.class]&&CFGetTypeID((__bridge CFTypeRef)value)!=CFBooleanGetTypeID()&&!CFNumberIsFloatType((__bridge CFNumberRef)value)&&[value longLongValue]>=minimum&&[value longLongValue]<=9007199254740991LL;}
static BOOL match(id value,NSString *pattern){if(![value isKindOfClass:NSString.class])return NO;NSRange range=[value rangeOfString:pattern options:NSRegularExpressionSearch];return range.location==0&&range.length==[value length];}
static BOOL digest(id value){return match(value,@"^[0-9a-f]{64}$");}
static BOOL identifier(id value){return match(value,@"^[A-Za-z0-9_-]{1,128}$");}
static BOOL schema(id value){return APClientInteger(value,1)&&[value longLongValue]==1;}
NSData *APClientJSON(id value,NSError **error){if(![NSJSONSerialization isValidJSONObject:value]){APClientFail(error,@"project_protocol_invalid");return nil;}NSData *raw=[NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingSortedKeys|NSJSONWritingWithoutEscapingSlashes error:NULL];if(!raw||raw.length>65536){APClientFail(error,@"project_output_limit");return nil;}return raw;}
NSDictionary *APDecodePairing(NSData *data,NSError **error){
 NSDictionary *pair=APStrictJSON(data,16384,error);
 if(!APClientKeys(pair,@[@"schema",@"endpoint",@"server_cert_sha256",@"companion_id",@"project_id",@"token",@"paths",@"selection_digest",@"grant_generation",@"sequence"],@[])||!schema(pair[@"schema"])||!identifier(pair[@"companion_id"])||!match(pair[@"project_id"],@"^[a-z][a-z0-9_-]{0,47}$")||!digest(pair[@"server_cert_sha256"])||!digest(pair[@"token"])||!digest(pair[@"selection_digest"])||!APClientInteger(pair[@"grant_generation"],1)||!APClientInteger(pair[@"sequence"],0)||!match(pair[@"endpoint"],@"^https://127\\.0\\.0\\.1:[1-9][0-9]{0,4}$")){APClientFail(error,@"project_pairing_invalid");return nil;}
 NSURLComponents *url=[NSURLComponents componentsWithString:pair[@"endpoint"]];if(url.port.intValue>65535||url.port.intValue<1){APClientFail(error,@"project_pairing_invalid");return nil;}
 APSelection *selection=APCreateSelection(pair[@"paths"],NULL);if(!selection||![selection.paths isEqual:pair[@"paths"]]||![selection.selectionDigest isEqual:pair[@"selection_digest"]]){APClientFail(error,@"project_pairing_invalid");return nil;}return pair;
}
NSDate *APClientDate(id value){if(!match(value,@"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\\.[0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})$"))return nil;NSISO8601DateFormatter *f=[NSISO8601DateFormatter new];f.formatOptions=NSISO8601DateFormatWithInternetDateTime;if([value containsString:@"."])f.formatOptions|=NSISO8601DateFormatWithFractionalSeconds;return [f dateFromString:value];}
NSString *APClientTimestamp(NSDate *value){NSISO8601DateFormatter *f=[NSISO8601DateFormatter new];f.formatOptions=NSISO8601DateFormatWithInternetDateTime|NSISO8601DateFormatWithFractionalSeconds;return [f stringFromDate:value];}
NSDictionary *APDecodeGrant(NSData *data,NSDictionary *pair,NSError **error){NSDictionary *reply=APStrictJSON(data,16384,error);if(!APClientKeys(reply,@[@"schema",@"grant"],@[])||!schema(reply[@"schema"])){APClientFail(error,@"project_protocol_invalid");return nil;}NSDictionary *g=reply[@"grant"];
 if(!APClientKeys(g,@[@"project_id",@"profile",@"selection_digest",@"companion_id",@"state",@"generation",@"sequence",@"updated_at"],@[@"connected_until"])||![g[@"project_id"] isEqual:pair[@"project_id"]]||![g[@"companion_id"] isEqual:pair[@"companion_id"]]||![g[@"selection_digest"] isEqual:pair[@"selection_digest"]]||![g[@"profile"] isEqual:APExporterProfile]||![@[@"active",@"paused",@"revoked",@"needs_selection",@"retired"] containsObject:g[@"state"]]||!APClientInteger(g[@"generation"],1)||!APClientInteger(g[@"sequence"],0)||!APClientDate(g[@"updated_at"])||(g[@"connected_until"]&&!APClientDate(g[@"connected_until"]))){APClientFail(error,@"project_protocol_invalid");return nil;}return g;
}
NSDictionary *APDecodePoll(NSData *data,NSDictionary *pair,NSNumber *generation,NSDate *now,NSError **error){if(error)*error=nil;NSDictionary *reply=APStrictJSON(data,16384,error);if(!APClientKeys(reply,@[@"schema",@"request"],@[])||!schema(reply[@"schema"])){APClientFail(error,@"project_protocol_invalid");return nil;}id value=reply[@"request"];if(value==NSNull.null)return nil;NSDictionary *r=value;
 if(!APClientKeys(r,@[@"schema",@"instance_id",@"request_id",@"task_id",@"run_id",@"project_id",@"grant_generation",@"operation",@"selection_digest",@"deadline_at"],@[])||!schema(r[@"schema"])||!digest(r[@"instance_id"])||!digest(r[@"request_id"])||!identifier(r[@"task_id"])||!identifier(r[@"run_id"])||![r[@"project_id"] isEqual:pair[@"project_id"]]||!APClientInteger(r[@"grant_generation"],1)||![r[@"grant_generation"] isEqual:generation]||![r[@"operation"] isEqual:@"snapshot"]||![r[@"selection_digest"] isEqual:pair[@"selection_digest"]]){APClientFail(error,@"project_protocol_invalid");return nil;}
 NSDate *deadline=APClientDate(r[@"deadline_at"]);NSTimeInterval remaining=[deadline timeIntervalSinceDate:now];if(!deadline||remaining<=0||remaining>15.5){APClientFail(error,@"project_request_stale");return nil;}return r;
}

BOOL APDecodeAccepted(NSData *data,NSError **error){NSDictionary *ack=APStrictJSON(data,4096,error);if(!APClientKeys(ack,@[@"schema",@"accepted"],@[])||!schema(ack[@"schema"])||CFGetTypeID((__bridge CFTypeRef)ack[@"accepted"])!=CFBooleanGetTypeID()||![ack[@"accepted"] boolValue])return APClientFail(error,@"project_response_ack_invalid");return YES;}
