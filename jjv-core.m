// jjv-core: host the JumpJump app's embedded Go core (xray fork with finalmask) standalone.
// Opens the core's own SOCKS proxy (masked tunnel) without the app or a system VPN.
// Usage: jjv-core <job.json>   where job.json = {"connopts":path,"env":path,"assets":dir,"socksPort":N,"log":path}
//   or   jjv-core api <config.json> <request.json>   -> drives ApiServiceCallApi, prints the response JSON.
#import <Foundation/Foundation.h>
#include <dlfcn.h>
#include <signal.h>
static NSString* core_lib(void){
  const char* e=getenv("JJV_CORE_LIB");
  if(e && *e) return [NSString stringWithUTF8String:e];
  return @"/Applications/jumpjumpvpn.app/Contents/PlugIns/jumpjumpvpn.service.appex/Contents/MacOS/jumpjumpvpn.service";
}
static void* H; static FILE* LOGF;
static void* sym(const char*n){ void*p=dlsym(H,n); if(!p){fprintf(stderr,"jjv-core: missing symbol %s\n",n); exit(3);} return p; }
static void logline(NSString*s){ if(!LOGF)return; fputs([s UTF8String],LOGF); fputc('\n',LOGF); fflush(LOGF); }
@interface Sup:NSObject @end
@implementation Sup
-(BOOL)fdConnProtect:(long)fd{ return YES; }                 // no TUN: nothing to protect
-(void)logOutput:(NSString*)s{ logline(s); }
-(void)networkStatusChanged:(long)n{}
-(void)shutdown:(long)n{ logline([NSString stringWithFormat:@"core shutdown %ld",n]); }
-(void)connectFinished:(NSString*)a success:(BOOL)b result:(NSString*)c{
  fprintf(stderr,"jjv-core: connectFinished success=%d\n",b);
  if(!b){ fprintf(stderr,"jjv-core: connect failed; see log\n"); logline(c); exit(1); }
}
-(void)onFinished:(NSString*)a success:(BOOL)b cancel:(BOOL)d result:(NSString*)c{}
-(void)onProgressUpdated:(NSString*)a progress:(double)p info:(NSString*)i{}
@end
typedef BOOL(*b_s_e)(NSString*,NSError**);
typedef NSString*(*s_s_e)(NSString*,NSError**);
typedef BOOL(*b_conn)(NSString*,id,NSString*,NSError**);
typedef void(*v_o)(id); typedef BOOL(*b0)(void);
static NSString* rf(NSString*p){ return [NSString stringWithContentsOfFile:p encoding:NSUTF8StringEncoding error:nil]; }

// api mode: InitApiService -> UpdateConfig(config) -> CallApi(request), print response JSON to stdout.
static int run_api(const char*cfgPath,const char*reqPath){
  H=dlopen([core_lib() UTF8String],RTLD_NOW|RTLD_GLOBAL);
  if(!H){ fprintf(stderr,"jjv-core: dlopen failed: %s\n",dlerror()); return 3; }
  Sup*s=[Sup new]; NSError*e=nil;
  ((b_s_e)sym("XvpnmobilesdkInitGlobalLogger"))(@"{\"logLevel\":\"warning\"}",&e);
  ((v_o)sym("XvpnmobilesdkInitApiService"))(s);
  NSString*cfg=rf([NSString stringWithUTF8String:cfgPath]);
  NSString*req=rf([NSString stringWithUTF8String:reqPath]);
  if(!cfg||!req){ fprintf(stderr,"jjv-core: cannot read api config/request\n"); return 2; }
  __block NSString*resp=nil; __block BOOL done=NO;
  [NSThread detachNewThreadWithBlock:^{
    NSError*ce=nil;
    if(!((b_s_e)sym("XvpnmobilesdkApiServiceUpdateConfig"))(cfg,&ce))
      fprintf(stderr,"jjv-core: UpdateConfig failed: %s\n",ce?[[ce description]UTF8String]:"?");
    NSError*re=nil;
    resp=((s_s_e)sym("XvpnmobilesdkApiServiceCallApi"))(req,&re);
    if(re) fprintf(stderr,"jjv-core: CallApi error: %s\n",[[re description]UTF8String]);
    done=YES; CFRunLoopStop(CFRunLoopGetMain());
  }];
  CFRunLoopRunInMode(kCFRunLoopDefaultMode,45,false);
  if(!done){ fprintf(stderr,"jjv-core: api timeout\n"); return 1; }
  printf("%s\n",resp?[resp UTF8String]:"");
  return resp?0:1;
}

int main(int argc,char**argv){@autoreleasepool{
  if(argc>=2 && strcmp(argv[1],"api")==0){
    if(argc<4){ fprintf(stderr,"usage: jjv-core api <config.json> <request.json>\n"); return 2; }
    setbuf(stderr,NULL);
    return run_api(argv[2],argv[3]);
  }
  if(argc<2){ fprintf(stderr,"usage: jjv-core <job.json>\n"); return 2; }
  setbuf(stderr,NULL);
  NSDictionary*job=[NSJSONSerialization JSONObjectWithData:[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]] options:0 error:nil];
  if(!job){ fprintf(stderr,"jjv-core: cannot read job file\n"); return 2; }
  NSString*logp=job[@"log"]; if(logp) LOGF=fopen([logp UTF8String],"w");
  // env from the node's coreRuntimeEnvVars
  for(NSString*kv in [rf(job[@"env"]) componentsSeparatedByString:@"\n"]){
    NSRange r=[kv rangeOfString:@"="]; if(r.location==NSNotFound)continue;
    setenv([[kv substringToIndex:r.location]UTF8String],[[kv substringFromIndex:r.location+1]UTF8String],1);
  }
  chdir([job[@"assets"] UTF8String]);            // core loads geoip.dat/geosite.dat from cwd
  H=dlopen([core_lib() UTF8String],RTLD_NOW|RTLD_GLOBAL);
  if(!H){ fprintf(stderr,"jjv-core: dlopen failed: %s\n",dlerror()); return 3; }
  Sup*s=[Sup new]; NSError*e=nil;
  ((b_s_e)sym("XvpnmobilesdkInitGlobalLogger"))(@"{\"logLevel\":\"warning\"}",&e);
  ((v_o)sym("XvpnmobilesdkInitProxyService"))(s);
  ((v_o)sym("XvpnmobilesdkInitProxyConnector"))(s);
  signal(SIGTERM,SIG_DFL); signal(SIGINT,SIG_DFL);
  NSString*opts=rf(job[@"connopts"]);
  [NSThread detachNewThreadWithBlock:^{
    NSError*er=nil; NSString*rq=[NSString stringWithFormat:@"jjv-%u",arc4random()];
    BOOL ok=((b_conn)sym("XvpnmobilesdkProxyConnectorStart"))(rq,s,opts,&er);
    if(!ok){ fprintf(stderr,"jjv-core: ProxyConnectorStart error: %s\n",er?[[er description]UTF8String]:"?"); exit(1); }
  }];
  b0 IsRun=(b0)sym("XvpnmobilesdkProxyServiceIsRunning");
  int port=[job[@"socksPort"] intValue];
  for(int i=0;i<40 && !(IsRun&&IsRun());i++) usleep(300000);
  if(!(IsRun&&IsRun())){ fprintf(stderr,"jjv-core: service did not start\n"); return 1; }
  fprintf(stderr,"jjv-core: READY socks5 [::1]:%d\n",port);
  [[NSRunLoop currentRunLoop] run];
}return 0;}
