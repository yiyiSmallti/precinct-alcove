// Run the actual Worker locally. Only the upstream identity providers are
// substituted, and no request or credential is logged.
import { createServer } from 'node:http';
import { randomBytes, generateKeyPairSync } from 'node:crypto';
import worker from '../services/email-auth-worker/src/index.mjs';

const {publicKey,privateKey}=generateKeyPairSync('ed25519');
const pub = publicKey.export({format:'der',type:'spki'}).subarray(-32).toString('base64');
const env = {
  FEISHU_ORIGIN: process.argv[2],
  SIGNING_PUBLIC_KEY_B64:pub,
  SIGNING_PRIVATE_KEY_PKCS8_B64:privateKey.export({format:'der',type:'pkcs8'}).toString('base64'),
  GROUP_KEY:'current:'+randomBytes(32).toString('base64'),
  OIDC_USERINFO:JSON.stringify({'https://id.example.test':'https://id.example.test/userinfo'}),
  WECOM_CORP_SECRETS:JSON.stringify({corp:randomBytes(32).toString('hex')}),
};
const usedCodes = new Set();
const corpToken = randomBytes(32).toString('hex');
const nativeFetch = globalThis.fetch;
globalThis.fetch = async (input, init) => {
  const req = new Request(input, init);
  const url = new URL(req.url);
  const endpoint = url.origin + url.pathname;
  if (env.FEISHU_ORIGIN && url.origin === env.FEISHU_ORIGIN) return nativeFetch(req);
  const reply = Response.json.bind(Response);
  if (endpoint==='https://qyapi.weixin.qq.com/cgi-bin/gettoken') {
    if (url.searchParams.get('corpid')!=='corp' || url.searchParams.get('corpsecret')!==JSON.parse(env.WECOM_CORP_SECRETS).corp) return reply({errcode:1});
    return reply({errcode:0, access_token:corpToken});
  }
  if (endpoint==='https://qyapi.weixin.qq.com/cgi-bin/auth/getuserinfo') {
    const code=url.searchParams.get('code');
    if (url.searchParams.get('access_token')!==corpToken || !code || usedCodes.has(code)) return reply({errcode:1});
    usedCodes.add(code);
    return reply({errcode:0, userid:'member'});
  }
  const token=(req.headers.get('authorization')||'').replace(/^Bearer /,'');
  if(!token || token.startsWith('invalid')) return reply({}, {status:401});
  const subject=token.startsWith('different')?'777':'123';
  switch(endpoint) {
    case 'https://api.github.com/user':return reply({id:Number(subject),login:'name'});
    case 'https://openidconnect.googleapis.com/v1/userinfo':
    case 'https://id.example.test/userinfo':return reply({sub:subject,name:'name'});
    case 'https://open.feishu.cn/open-apis/authen/v1/user_info':return reply({code:0,data:{union_id:subject,name:'name'}});
    default:return reply({},{status:404});
  }
};
const server=createServer(async (req,res)=>{
  try {
    const chunks=[];
    for await (const chunk of req) chunks.push(chunk);
    const request=new Request(env.ISSUER+req.url,{method:req.method,headers:req.headers,body:chunks.length?Buffer.concat(chunks):undefined});
    const out=await worker.fetch(request,env);
    res.writeHead(out.status, Object.fromEntries(out.headers));
    res.end(Buffer.from(await out.arrayBuffer()));
  } catch { res.writeHead(500);res.end(); }
});
server.listen(0,'127.0.0.1',()=>{
  env.ISSUER='http://127.0.0.1:'+server.address().port;
  console.log(JSON.stringify({endpoint:env.ISSUER,pub}));
});
