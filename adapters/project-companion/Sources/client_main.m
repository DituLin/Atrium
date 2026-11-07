#import <AppKit/AppKit.h>
#import "APCompanionClient.h"
@interface APClientApp : NSObject <NSApplicationDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextView *output;
@property(strong) APCompanionClient *client;
@property(strong) NSTimer *timer;
@property(strong) dispatch_queue_t work;
@property BOOL busy;
@property(copy) NSString *uiCode;
@end
@implementation APClientApp
- (NSURL *)storage {
 NSURL *base=[[[NSFileManager defaultManager] URLsForDirectory:NSApplicationSupportDirectory inDomains:NSUserDomainMask] firstObject];base=[base URLByAppendingPathComponent:@"AtriumProjectCompanion" isDirectory:YES];
 [[NSFileManager defaultManager] createDirectoryAtURL:base withIntermediateDirectories:YES attributes:@{NSFilePosixPermissions:@0700} error:NULL];return base;
}
- (void)render {
 NSDictionary *s=self.client.status;NSMutableArray *lines=[NSMutableArray arrayWithArray:@[@"Only explicitly listed files are read. No project writes, Git, shell or model calls.",@"Pairing and directory selection are separate approvals. Closing this window keeps the app running.",@"Pause/revoke stop local reads immediately; daemon confirmation is shown separately.",@"The 15s deadline is cooperative; the daemon rejects late results.",@""]];
 if(self.uiCode.length)[lines addObject:self.uiCode];
 if(!s||![s[@"paired"] boolValue]){[lines addObject:@"Import a private project pairing file to begin."];if(s[@"code"])[lines addObject:[@"Status: " stringByAppendingString:s[@"code"]]];}
 else {[lines addObject:[NSString stringWithFormat:@"Project: %@",s[@"project_id"]]];[lines addObject:[NSString stringWithFormat:@"Local desired state: %@ · daemon acknowledged state: %@",s[@"desired_state"],s[@"confirmed_state"]]];[lines addObject:[NSString stringWithFormat:@"Generation: %@ · sequence: %@ · pending: %@",s[@"generation"],s[@"sequence"],[s[@"pending"] boolValue]?@"yes":@"no"]];[lines addObject:[@"Status: " stringByAppendingString:s[@"code"]]];[lines addObject:@"Explicit selected file list (directory permission does not add files):"];for(NSString *path in s[@"paths"])[lines addObject:[@"  " stringByAppendingString:path]];}
 self.output.string=[lines componentsJoinedByString:@"\n"];
}
- (void)applicationDidFinishLaunching:(NSNotification *)notification {
 self.work=dispatch_queue_create("com.atrium.project-companion.worker",DISPATCH_QUEUE_SERIAL);NSError *error=nil;self.client=[[APCompanionClient alloc] initWithStorage:self.storage transport:nil error:&error];if(!self.client)self.uiCode=APClientError(error);
 self.window=[[NSWindow alloc] initWithContentRect:NSMakeRect(0,0,840,570) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskMiniaturizable backing:NSBackingStoreBuffered defer:NO];self.window.title=@"Atrium — Selected Project Access";
 NSTextField *heading=[NSTextField labelWithString:@"Project-scoped read-only companion"];
 heading.font=[NSFont systemFontOfSize:19 weight:NSFontWeightSemibold];heading.frame=NSMakeRect(24,516,790,28);[self.window.contentView addSubview:heading];
 NSScrollView *scroll=[[NSScrollView alloc] initWithFrame:NSMakeRect(24,120,792,380)];self.output=[[NSTextView alloc] initWithFrame:scroll.bounds];self.output.editable=NO;self.output.richText=NO;self.output.font=[NSFont monospacedSystemFontOfSize:13 weight:NSFontWeightRegular];scroll.documentView=self.output;scroll.hasVerticalScroller=YES;[self.window.contentView addSubview:scroll];
 NSArray *labels=@[@"Import pairing file",@"Select project directory",@"Pause reads",@"Resume reads",@"Revoke directory",@"Hide window",@"Forget local pairing",@"Exit app"];
 SEL actions[]={@selector(importPair:),@selector(selectProject:),@selector(pause:),@selector(resume:),@selector(revoke:),@selector(hide:),@selector(localForget:),@selector(exitApp:)};
 for(int i=0;i<8;i++){NSButton *button=[NSButton buttonWithTitle:labels[i] target:self action:actions[i]];button.bezelStyle=NSBezelStyleRounded;button.frame=NSMakeRect(24+(i%4)*200,65-(i/4)*42,192,34);[self.window.contentView addSubview:button];if(!self.client&&i<5)button.enabled=NO;}
 [self.window center];[self.window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[self render];self.timer=[NSTimer scheduledTimerWithTimeInterval:2 target:self selector:@selector(tick:) userInfo:nil repeats:YES];
}
- (void)tick:(id)sender {if(self.busy||!self.client)return;self.busy=YES;dispatch_async(self.work,^{[self.client tick];dispatch_async(dispatch_get_main_queue(),^{self.busy=NO;[self render];});});}
- (void)importPair:(id)sender {
 NSOpenPanel *panel=[NSOpenPanel openPanel];panel.title=@"Import private Atrium project pairing";panel.message=@"Select the installer-generated mode-0600 JSON pairing file. It contains a project-only token, never the dashboard token. Importing does not read a project directory.";panel.prompt=@"Import pairing";panel.canChooseDirectories=NO;panel.canChooseFiles=YES;panel.resolvesAliases=NO;panel.allowsMultipleSelection=NO;
 if([panel runModal]!=NSModalResponseOK)return;BOOL access=[panel.URL startAccessingSecurityScopedResource];NSError *error=nil;
 @try{NSData *data=APReadPrivateFile(panel.URL,16384,&error);if(data&&[self.client importPairing:data error:&error])self.uiCode=@"PAIRING_IMPORTED_NO_DIRECTORY_ACCESS";else self.uiCode=APClientError(error);}@finally{if(access)[panel.URL stopAccessingSecurityScopedResource];}[self render];
}
- (void)selectProject:(id)sender {
 NSDictionary *s=self.client.status;if(![s[@"paired"] boolValue]){self.uiCode=@"IMPORT_PAIRING_FIRST";[self render];return;}
 NSOpenPanel *panel=[NSOpenPanel openPanel];panel.title=@"Select one project directory for listed files";panel.message=[NSString stringWithFormat:@"Read-only local export of exactly: %@. No project writes, code execution or external model disclosure. Results go only to the paired local Atrium daemon.",[s[@"paths"] componentsJoinedByString:@", "]];panel.prompt=@"Allow selected-file reads";panel.canChooseDirectories=YES;panel.canChooseFiles=NO;panel.canCreateDirectories=NO;panel.resolvesAliases=NO;panel.allowsMultipleSelection=NO;
 if([panel runModal]!=NSModalResponseOK)return;NSError *error=nil;self.uiCode=[self.client selectRoot:panel.URL error:&error]?@"LOCAL_SCOPE_SELECTED_DAEMON_ACK_PENDING":APClientError(error);[self render];[self tick:nil];
}
- (void)change:(NSString *)state {NSError *error=nil;self.uiCode=[self.client setDesiredState:state error:&error]?@"LOCAL_STATE_UPDATED_DAEMON_ACK_PENDING":APClientError(error);[self render];[self tick:nil];}
- (void)pause:(id)sender {[self change:@"paused"];}
- (void)resume:(id)sender {[self change:@"active"];}
- (void)revoke:(id)sender {[self change:@"revoked"];}
- (void)hide:(id)sender {[self.window orderOut:nil];}
- (void)localForget:(id)sender {
 NSAlert *alert=[NSAlert new];alert.messageText=@"Forget local pairing only?";alert.informativeText=@"Stop local reads and remove this app's pairing and bookmark. This does not confirm daemon revocation; the old daemon connection expires after its last 30-second renewal. Importing a new pairing will require a new directory selection.";[alert addButtonWithTitle:@"Forget locally"];[alert addButtonWithTitle:@"Cancel"];
 if([alert runModal]!=NSAlertFirstButtonReturn)return;NSError *error=nil;self.uiCode=[self.client forgetLocalPairing:&error]?@"LOCAL_PAIRING_FORGOTTEN_DAEMON_REVOKE_UNCONFIRMED":APClientError(error);[self render];
}
- (void)exitApp:(id)sender {[NSApp terminate:nil];}
- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {[self.window makeKeyAndOrderFront:nil];return YES;}
- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender{return NO;}
- (void)applicationWillTerminate:(NSNotification *)notification {[self.timer invalidate];}
@end
int main(int argc,const char **argv){@autoreleasepool{NSApplication *app=NSApplication.sharedApplication;[app setActivationPolicy:NSApplicationActivationPolicyRegular];APClientApp *delegate=[APClientApp new];app.delegate=delegate;[app run];}return 0;}
