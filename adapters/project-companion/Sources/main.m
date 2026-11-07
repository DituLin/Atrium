#import <AppKit/AppKit.h>
#import "APExporter.h"
#include <sys/stat.h>
#include <fcntl.h>
#include <unistd.h>
#include <errno.h>
#include <stdlib.h>
#include <string.h>

@interface APFixtureApp : NSObject <NSApplicationDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextView *output;
@property(strong) NSArray<NSButton *> *buttons;
@property(strong) NSDictionary *fixture;
@property(strong) APSelection *selection;
@property(copy) NSString *launchID;
@property(copy) NSString *mode;
@property BOOL busy;
@end
@implementation APFixtureApp
- (NSURL *)storage {
 NSURL *base=[[[NSFileManager defaultManager] URLsForDirectory:NSApplicationSupportDirectory inDomains:NSUserDomainMask] firstObject];
 base=[base URLByAppendingPathComponent:@"AtriumFixtureExporter" isDirectory:YES];
 [[NSFileManager defaultManager] createDirectoryAtURL:base withIntermediateDirectories:YES attributes:@{NSFilePosixPermissions:@0700} error:NULL];return base;
}
- (NSURL *)bookmark {return [self.storage URLByAppendingPathComponent:@"bookmark.bin"];}
- (void)publish:(NSArray *)codes export:(NSDictionary *)result {
 NSMutableArray *lines=[NSMutableArray arrayWithArray:@[@"Synthetic directory only. No production service or model connection.",[@"Mode: " stringByAppendingString:self.mode?:@"startup"]]];
 [lines addObjectsFromArray:codes];
 if(result)[lines addObject:[NSString stringWithFormat:@"Files: %lu · selected-text-v1 · complete",(unsigned long)[result[@"files"] count]]];
 self.output.string=[lines componentsJoinedByString:@"\n"];
 NSDictionary *status=@{@"schema":@1,@"launch_id":self.launchID,@"mode":self.mode?:@"startup",@"codes":codes,@"synthetic_only":@YES,@"selection_digest":self.selection.selectionDigest?:@"",@"files":@([result[@"files"] count])};
 NSData *raw=[NSJSONSerialization dataWithJSONObject:status options:NSJSONWritingSortedKeys error:NULL];
 NSURL *url=[self.storage URLByAppendingPathComponent:@"status.json"];
 [raw writeToURL:url options:NSDataWritingAtomic error:NULL];[[NSFileManager defaultManager] setAttributes:@{NSFilePosixPermissions:@0600} ofItemAtPath:url.path error:NULL];
 if(result){url=[self.storage URLByAppendingPathComponent:@"last-export.json"];raw=[NSJSONSerialization dataWithJSONObject:result options:NSJSONWritingSortedKeys|NSJSONWritingWithoutEscapingSlashes error:NULL];[raw writeToURL:url options:NSDataWritingAtomic error:NULL];[[NSFileManager defaultManager] setAttributes:@{NSFilePosixPermissions:@0600} ofItemAtPath:url.path error:NULL];}
}
- (BOOL)expected:(NSURL *)url physical:(BOOL)physical {
 NSURL *expected=[NSURL fileURLWithPath:self.fixture[@"fixture_directory"] isDirectory:YES];
 if(!url.isFileURL||![url.URLByStandardizingPath.path isEqual:expected.URLByStandardizingPath.path])return NO;
 if(!physical)return YES;
 struct stat info;char actual[PATH_MAX];
 return lstat(url.path.fileSystemRepresentation,&info)==0&&S_ISDIR(info.st_mode)&&realpath(url.path.fileSystemRepresentation,actual)!=NULL&&strcmp(actual,[self.fixture[@"fixture_directory"] fileSystemRepresentation])==0;
}
- (void)applicationDidFinishLaunching:(NSNotification *)notification {
 self.launchID=NSUUID.UUID.UUIDString;self.mode=@"startup";
 self.window=[[NSWindow alloc] initWithContentRect:NSMakeRect(0,0,760,470) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskMiniaturizable backing:NSBackingStoreBuffered defer:NO];self.window.title=@"Atrium — Bounded Export Fixture";
 NSTextField *heading=[NSTextField labelWithString:@"Selected files · bounded UTF-8 export · synthetic OS validation"];
 heading.font=[NSFont systemFontOfSize:17 weight:NSFontWeightSemibold];heading.frame=NSMakeRect(24,416,712,30);[self.window.contentView addSubview:heading];
 NSScrollView *scroll=[[NSScrollView alloc] initWithFrame:NSMakeRect(24,90,712,310)];self.output=[[NSTextView alloc] initWithFrame:scroll.bounds];self.output.editable=NO;self.output.richText=NO;self.output.font=[NSFont monospacedSystemFontOfSize:13 weight:NSFontWeightRegular];scroll.documentView=self.output;scroll.hasVerticalScroller=YES;[self.window.contentView addSubview:scroll];
 NSArray *labels=@[@"Choose synthetic folder",@"Run bounded export",@"Forget bookmark",@"Exit"];
 SEL actions[]={@selector(selectFixture:),@selector(runManual:),@selector(forget:),@selector(exitApp:)};NSMutableArray *buttons=[NSMutableArray array];
 for(int i=0;i<4;i++){NSButton *button=[NSButton buttonWithTitle:labels[i] target:self action:actions[i]];button.bezelStyle=NSBezelStyleRounded;button.frame=NSMakeRect(24+i*180,30,174,34);[self.window.contentView addSubview:button];[buttons addObject:button];}self.buttons=buttons;
 [self.window center];[self.window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];
 NSURL *manifest=[NSBundle.mainBundle URLForResource:@"fixture" withExtension:@"json"];NSData *raw=[NSData dataWithContentsOfURL:manifest];
 if(raw.length>0&&raw.length<=4096)self.fixture=[NSJSONSerialization JSONObjectWithData:raw options:0 error:NULL];
 if(![self.fixture isKindOfClass:NSDictionary.class]||![self.fixture[@"fixture_directory"] isKindOfClass:NSString.class]||![self.fixture[@"paths"] isKindOfClass:NSArray.class]||![self.fixture[@"expected_sha256"] isKindOfClass:NSDictionary.class]){[self publish:@[@"FIXTURE_CONFIG_INVALID"] export:nil];for(NSButton *b in self.buttons)if(b!=self.buttons.lastObject)b.enabled=NO;return;}
 self.selection=APCreateSelection(self.fixture[@"paths"],NULL);
 if(!self.selection){[self publish:@[@"FIXTURE_CONFIG_INVALID"] export:nil];return;}
 if([[NSFileManager defaultManager] fileExistsAtPath:self.bookmark.path]){self.mode=@"restored_launch";[self probe];}else [self publish:@[@"NEEDS_SYNTHETIC_SELECTION"] export:nil];
}
- (void)selectFixture:(id)sender {
 if(self.busy)return;
 NSOpenPanel *panel=[NSOpenPanel openPanel];panel.title=@"Choose the supplied synthetic Selected directory";panel.message=@"This fixture app rejects other directories. Reads only README.md and src/main.go; no project writes, subprocesses or network.";panel.prompt=@"Use synthetic folder";panel.canChooseDirectories=YES;panel.canChooseFiles=NO;panel.canCreateDirectories=NO;panel.resolvesAliases=NO;panel.allowsMultipleSelection=NO;panel.directoryURL=[[NSURL fileURLWithPath:self.fixture[@"fixture_directory"] isDirectory:YES] URLByDeletingLastPathComponent];
 if([panel runModal]!=NSModalResponseOK){[self publish:@[@"SELECTION_CANCELLED"] export:nil];return;}
 if(![self expected:panel.URL physical:YES]){[self publish:@[@"NON_FIXTURE_SELECTION_REJECTED"] export:nil];return;}
 NSData *data=[panel.URL bookmarkDataWithOptions:NSURLBookmarkCreationWithSecurityScope|NSURLBookmarkCreationSecurityScopeAllowOnlyReadAccess includingResourceValuesForKeys:nil relativeToURL:nil error:NULL];
 if(!data||![data writeToURL:self.bookmark options:NSDataWritingAtomic error:NULL]){[self publish:@[@"BOOKMARK_CREATE_FAILED"] export:nil];return;}
 [[NSFileManager defaultManager] setAttributes:@{NSFilePosixPermissions:@0600} ofItemAtPath:self.bookmark.path error:NULL];self.mode=@"after_selection";[self probe];
}
- (void)runManual:(id)sender {if(!self.busy){self.mode=@"manual_probe";[self probe];}}
- (void)forget:(id)sender {if(self.busy)return;[[NSFileManager defaultManager] removeItemAtURL:self.bookmark error:NULL];[self publish:@[@"BOOKMARK_FORGOTTEN_LOCAL_ONLY"] export:nil];}
- (void)exitApp:(id)sender {[NSApp terminate:nil];}
- (void)probe {
 if(self.busy)return;self.busy=YES;for(NSButton *b in self.buttons)if(b!=self.buttons.lastObject)b.enabled=NO;
 [self publish:@[@"EXPORT_RUNNING_COOPERATIVE_DEADLINE"] export:nil];
 dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED,0),^{@autoreleasepool{
  NSMutableArray *codes=[NSMutableArray array];NSDictionary *result=nil;
  NSData *bookmark=[NSData dataWithContentsOfURL:self.bookmark];BOOL stale=NO;
  NSURL *root=bookmark.length<=65536?[NSURL URLByResolvingBookmarkData:bookmark options:NSURLBookmarkResolutionWithSecurityScope|NSURLBookmarkResolutionWithoutUI relativeToURL:nil bookmarkDataIsStale:&stale error:NULL]:nil;
  if(!root)[codes addObject:@"BOOKMARK_RESOLVE_FAILED"];
  else if(stale)[codes addObject:@"BOOKMARK_STALE_NEEDS_SELECTION"];
  else if(![self expected:root physical:NO])[codes addObject:@"BOOKMARK_SCOPE_MISMATCH"];
  else if(![root startAccessingSecurityScopedResource])[codes addObject:@"SCOPE_START_FAILED"];
  else {@try{
   if(![self expected:root physical:YES])[codes addObject:@"BOOKMARK_SCOPE_MISMATCH"];
   else {
    [codes addObject:@"SCOPE_STARTED"];NSError *error=nil;result=APExportDirectory(root,self.selection,15,nil,&error);
    if(!result)[codes addObject:APErrorCode(error)];
    else {BOOL match=YES;for(NSDictionary *f in result[@"files"])if(![f[@"sha256"] isEqual:self.fixture[@"expected_sha256"][f[@"path"]]])match=NO;[codes addObject:match?@"BOUNDED_EXPORT_HASH_PASS":@"BOUNDED_EXPORT_HASH_FAIL"];}
    int fd=open([[root URLByAppendingPathComponent:@"README.md"] path].fileSystemRepresentation,O_WRONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC);
    if(fd>=0){close(fd);[codes addObject:@"WRITE_OPEN_ALLOWED_FAIL_NO_BYTES_WRITTEN"];}else [codes addObject:(errno==EPERM||errno==EACCES)?@"WRITE_DENIED_PASS":@"WRITE_PROBE_OTHER_ERROR"];
    NSString *sibling=[self.fixture[@"fixture_directory"] stringByDeletingLastPathComponent];sibling=[sibling stringByAppendingPathComponent:@"sibling.txt"];
    fd=open(sibling.fileSystemRepresentation,O_RDONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC);if(fd>=0){close(fd);[codes addObject:@"SIBLING_READ_ALLOWED_FAIL"];}else[codes addObject:(errno==EPERM||errno==EACCES)?@"SIBLING_READ_DENIED_PASS":@"SIBLING_PROBE_OTHER_ERROR"];
    for(NSString *path in @[@"linked.txt",@"pipe.txt"]){NSError *denial=nil;NSDictionary *bad=APExportDirectory(root,APCreateSelection(@[path],NULL),15,nil,&denial);BOOL blocked=!bad&&[APErrorCode(denial) isEqual:@"project_path_unsafe"];[codes addObject:[NSString stringWithFormat:@"%@_%@",[path isEqual:@"linked.txt"]?@"SYMLINK":@"FIFO",blocked?@"DENIED_PASS":@"DENIAL_FAIL"]];}
   }
  }@finally{[root stopAccessingSecurityScopedResource];}}
  dispatch_async(dispatch_get_main_queue(),^{self.busy=NO;for(NSButton *b in self.buttons)b.enabled=YES;[self publish:codes export:result];});
 }});
}
- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender{return YES;}
@end
int main(int argc,const char **argv){@autoreleasepool{NSApplication *app=NSApplication.sharedApplication;[app setActivationPolicy:NSApplicationActivationPolicyRegular];APFixtureApp *delegate=[APFixtureApp new];app.delegate=delegate;[app run];}return 0;}
