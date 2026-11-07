#import "../Sources/APExporter.h"
#import <Foundation/Foundation.h>
#include <sys/stat.h>
#include <unistd.h>
#include <fcntl.h>
#include <stdio.h>
static int assertions=0;
#define CHECK(...) do { assertions++; if(!(__VA_ARGS__)){fprintf(stderr,"FAIL line %d: %s\n",__LINE__,#__VA_ARGS__);exit(1);} } while(0)
static NSString *fixture;
static NSURL *rootURL;
static void put(NSString *relative, NSData *data){NSString *path=[fixture stringByAppendingPathComponent:relative];[[NSFileManager defaultManager] createDirectoryAtPath:[path stringByDeletingLastPathComponent] withIntermediateDirectories:YES attributes:nil error:NULL];CHECK([data writeToFile:path atomically:NO]);}
static NSData *text(NSString *s){return [s dataUsingEncoding:NSUTF8StringEncoding];}
static NSDictionary *readFiles(NSArray *paths, NSError **error){APSelection *selection=APCreateSelection(paths,error);if(!selection)return nil;return APExportDirectory(rootURL,selection,15,nil,error);}
static void expectFailure(NSArray *paths,NSString *code){NSError *e=nil;CHECK(readFiles(paths,&e)==nil);CHECK([APErrorCode(e) isEqual:code]);}
int main(){@autoreleasepool{
 char temp[]="/private/tmp/atrium-exporter-test-XXXXXX";CHECK(mkdtemp(temp)!=NULL);fixture=[NSString stringWithUTF8String:temp];rootURL=[NSURL fileURLWithPath:fixture isDirectory:YES];
 @try{
 put(@"README.md",text(@"Synthetic text\n"));put(@"src/main.go",text(@"package sample\n"));
 NSError *error=nil;APSelection *selection=APCreateSelection(@[@"src/main.go",@"README.md"],&error);CHECK(selection!=nil);CHECK(error==nil);CHECK([selection.paths isEqual:@[@"README.md",@"src/main.go"]]);
 NSDictionary *result=APExportDirectory(rootURL,selection,15,nil,&error);CHECK(result!=nil);CHECK([result[@"coverage_complete"] boolValue]);CHECK([result[@"files"] count]==2);CHECK([result[@"files"][0][@"text"] isEqual:@"Synthetic text\n"]);
 CHECK([selection.selectionDigest isEqual:@"c4ff11d0a7acb9075e28af9102c323b6c50f26cbf109287f2b89fda427942126"]);
 for(NSArray *invalid in @[@[],@[@"../escape"],@[@"/absolute"],@[@"a//b"],@[@"a/./b"],@[@"a\\b"],@[@"space file"],@[@"文件.txt"],@[@"README.md",@"readme.md"],@[@"a",@"a/b"],@[@"a/b",@"A/c"],@[@".env"],@[@"secret.txt"],@[@"src/id_rsa"],@[@"config.pem"],@[@".git/config"]]){error=nil;CHECK(APCreateSelection(invalid,&error)==nil);CHECK([APErrorCode(error) isEqual:@"project_input_invalid"]);}
 NSString *nulPath=[NSString stringWithFormat:@"README.md%Ctail",(unichar)0];CHECK(APCreateSelection(@[nulPath],&error)==nil);
 CHECK(APCreateSelection(@[@"a",@"b",@"c",@"d",@"e",@"f",@"g",@"h",@"i"],&error)==nil);
 put(@"empty.txt",[NSData data]);result=readFiles(@[@"empty.txt"],&error);CHECK(result!=nil);CHECK([result[@"files"][0][@"sha256"] isEqual:@"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"]);
 put(@"bad.txt",[NSData dataWithBytes:"\xff" length:1]);expectFailure(@[@"bad.txt"],@"project_invalid_utf8");put(@"nul.txt",[NSData dataWithBytes:"a\0b" length:3]);expectFailure(@[@"nul.txt"],@"project_invalid_utf8");
 put(@"large.txt",[NSMutableData dataWithLength:8193]);expectFailure(@[@"large.txt"],@"project_output_limit");
 NSMutableArray *many=[NSMutableArray array];for(int i=0;i<5;i++){NSString *p=[NSString stringWithFormat:@"size%d.txt",i];put(p,text([@"a" stringByPaddingToLength:8192 withString:@"a" startingAtIndex:0]));[many addObject:p];}expectFailure(many,@"project_output_limit");
 CHECK(symlink("README.md",[fixture stringByAppendingPathComponent:@"linked.txt"].fileSystemRepresentation)==0);expectFailure(@[@"linked.txt"],@"project_path_unsafe");
 CHECK(symlink("src",[fixture stringByAppendingPathComponent:@"alias"].fileSystemRepresentation)==0);expectFailure(@[@"alias/main.go"],@"project_path_unsafe");
 CHECK(mkfifo([fixture stringByAppendingPathComponent:@"pipe.txt"].fileSystemRepresentation,0600)==0);expectFailure(@[@"pipe.txt"],@"project_path_unsafe");
 CHECK(link([fixture stringByAppendingPathComponent:@"README.md"].fileSystemRepresentation,[fixture stringByAppendingPathComponent:@"hard.txt"].fileSystemRepresentation)==0);expectFailure(@[@"hard.txt"],@"project_path_unsafe");CHECK(unlink([fixture stringByAppendingPathComponent:@"hard.txt"].fileSystemRepresentation)==0);
 expectFailure(@[@"readme.md"],@"project_path_unsafe");expectFailure(@[@"src"],@"project_path_unsafe");expectFailure(@[@"missing.txt"],@"project_access_unavailable");
 CHECK(APExportDirectory(rootURL,selection,0,nil,&error)==nil);CHECK(APExportDirectory(rootURL,selection,16,nil,&error)==nil);
 error=nil;CHECK(APExportDirectory(rootURL,selection,15,^BOOL{return YES;},&error)==nil);CHECK([APErrorCode(error) isEqual:@"project_request_cancelled"]);

 // Mutable caller input cannot silently extend the frozen list.
 NSMutableString *mutable=[NSMutableString stringWithString:@"README.md"];APSelection *frozen=APCreateSelection(@[mutable],&error);[mutable appendString:@".other"];CHECK([frozen.paths[0] isEqual:@"README.md"]);
 // Exact-limit valid text preserves UTF-8 bytes, CRLF, and no final newline.
 put(@"crlf.txt",text(@"first\r\nlast"));result=readFiles(@[@"crlf.txt"],&error);CHECK([result[@"files"][0][@"text"] isEqual:@"first\r\nlast"]);
 result=readFiles([many subarrayWithRange:NSMakeRange(0,4)],&error);CHECK(result!=nil);
 NSMutableData *escaped=[NSMutableData dataWithLength:8192];memset(escaped.mutableBytes,1,escaped.length);for(int i=0;i<4;i++)put(many[i],escaped);expectFailure([many subarrayWithRange:NSMakeRange(0,4)],@"project_output_limit");
 put(@"bom.txt",[NSData dataWithBytes:"\xef\xbb\xbfhello" length:8]);result=readFiles(@[@"bom.txt"],&error);CHECK(result!=nil);CHECK([[result[@"files"][0][@"text"] dataUsingEncoding:NSUTF8StringEncoding] isEqual:[NSData dataWithBytes:"\xef\xbb\xbfhello" length:8]]);
 // Cooperative cancellation callback also acts as a deterministic external
 // writer in these tests; it never grants exporter mutation capability.
 APSelection *single=APCreateSelection(@[@"README.md"],&error);__block NSUInteger checks=0;
 error=nil;result=APExportDirectory(rootURL,single,15,^BOOL{checks++;if(checks>=4)put(@"README.md",text([NSString stringWithFormat:@"change %lu",(unsigned long)checks]));return NO;},&error);CHECK(result==nil);CHECK([APErrorCode(error) isEqual:@"project_changed_during_read"]);
 put(@"README.md",text(@"Synthetic text\n"));checks=0;
 error=nil;result=APExportDirectory(rootURL,single,15,^BOOL{checks++;if(checks==4){NSString *old=[fixture stringByAppendingPathComponent:@"README.md"];CHECK(rename(old.fileSystemRepresentation,[fixture stringByAppendingPathComponent:@"old.txt"].fileSystemRepresentation)==0);put(@"README.md",text(@"Synthetic text\n"));}return NO;},&error);CHECK(result==nil);CHECK([APErrorCode(error) isEqual:@"project_changed_during_read"]);
 checks=0;error=nil;result=APExportDirectory(rootURL,single,.001,^BOOL{if(++checks==2)usleep(3000);return NO;},&error);CHECK(result==nil);CHECK([APErrorCode(error) isEqual:@"project_deadline_exceeded"]);
 NSString *moved=[fixture stringByAppendingString:@"-moved"];checks=0;
 error=nil;result=APExportDirectory(rootURL,single,15,^BOOL{if(++checks==4){CHECK(rename(fixture.fileSystemRepresentation,moved.fileSystemRepresentation)==0);CHECK(mkdir(fixture.fileSystemRepresentation,0700)==0);}return NO;},&error);CHECK(result==nil);CHECK([APErrorCode(error) isEqual:@"project_changed_during_read"]);[[NSFileManager defaultManager] removeItemAtPath:moved error:NULL];
 printf("{\"status\":\"passed\",\"assertions\":%d}\n",assertions);
 }@finally{[[NSFileManager defaultManager] removeItemAtPath:fixture error:NULL];}
 return 0;}}
