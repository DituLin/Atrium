#import "../Sources/APClientIO.h"
#include <sys/stat.h>
#include <unistd.h>
#include <stdio.h>
#define CHECK(...) do{if(!(__VA_ARGS__)){fprintf(stderr,"FAIL line %d\n",__LINE__);return 1;}}while(0)
int main(){@autoreleasepool{char path[]="/private/tmp/atrium-native-io-XXXXXX";CHECK(mkdtemp(path)!=NULL);NSURL *dir=[NSURL fileURLWithPath:[NSString stringWithUTF8String:path] isDirectory:YES];NSURL *file=[dir URLByAppendingPathComponent:@"state.json"];NSData *bytes=[@"synthetic-private" dataUsingEncoding:NSUTF8StringEncoding];NSError *error=nil;
 CHECK(APWritePrivateFile(dir,@"state.json",bytes,&error));CHECK([APReadPrivateFile(file,16384,&error) isEqual:bytes]);struct stat info;CHECK(lstat(file.path.fileSystemRepresentation,&info)==0);CHECK((info.st_mode&0777)==0600);
 CHECK(APReadPrivateFile(file,2,&error)==nil);CHECK(APWritePrivateFile(dir,@"../escape",bytes,&error)==NO);
 CHECK(chmod(file.path.fileSystemRepresentation,0644)==0);CHECK(APReadPrivateFile(file,16384,&error)==nil);CHECK(chmod(file.path.fileSystemRepresentation,0600)==0);
 NSURL *alias=[dir URLByAppendingPathComponent:@"alias.json"];CHECK(symlink("state.json",alias.path.fileSystemRepresentation)==0);CHECK(APReadPrivateFile(alias,16384,&error)==nil);CHECK(APWritePrivateFile(dir,@"alias.json",bytes,&error)==NO);
 CHECK(APWritePrivateFile(dir,@"state.json",[@"updated" dataUsingEncoding:NSUTF8StringEncoding],&error));CHECK(APReadPrivateFile(file,16384,&error).length==7);
 CHECK(chmod(dir.path.fileSystemRepresentation,0755)==0);CHECK(APWritePrivateFile(dir,@"state.json",bytes,&error)==NO);CHECK(chmod(dir.path.fileSystemRepresentation,0700)==0);
 [[NSFileManager defaultManager] removeItemAtURL:dir error:NULL];puts("{\"status\":\"passed\",\"private_io\":true}");return 0;}}
