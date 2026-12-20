// Destinations come exclusively from this worker or deployment settings.
// Never redirect a provider credential to an address supplied by a client.
const issuers = {
  github: 'https://github.com',
  google: 'https://accounts.google.com',
  feishu: 'https://open.feishu.cn',
  wecom: 'https://qyapi.weixin.qq.com',
};

async function userInfo(endpoint, token) {
  const headers = {accept: 'application/json', 'user-agent': 'Alcove'};
  if (token) headers.authorization = 'Bearer ' + token;
  const response = await fetch(endpoint, {headers, redirect:'error', signal:AbortSignal.timeout(10000)});
  if (!response.ok) throw new Error('provider rejected credential');
  return response.json();
}

function configured(raw, key) {
  const map = JSON.parse(raw || '{}');
  return Object.hasOwn(map, key) && typeof map[key] === 'string' ? map[key] : '';
}

// WeCom codes are single-use. Redeem at the issuer once, using a credential
// scoped to the configured corporation if getuserinfo omits the corp id.
async function wecom(env, body, issuer) {
  const corp = body.clientId;
  if (typeof corp !== 'string' || !/^[a-zA-Z0-9_-]+$/.test(corp) || !body.code) return null;
  const secret = configured(env.WECOM_CORP_SECRETS, corp);
  let token = body.accessToken;
  if (secret) {
    const q = new URLSearchParams({corpid:corp,corpsecret:secret});
    const res = await userInfo(issuer + '/cgi-bin/gettoken?' + q);
    if (res.errcode !== 0 || !res.access_token) return null;
    token = res.access_token;
  }
  if (!token) return null;
  const q = new URLSearchParams({access_token:token,code:body.code});
  const info = await userInfo(issuer + '/cgi-bin/auth/getuserinfo?' + q);
  if (info.errcode !== 0 || (info.corpid ? info.corpid !== corp : !secret)) return null;
  const member = info.open_userid || info.userid || info.UserId || info.openid || info.OpenId;
  return member ? {subject:corp + '/' + member,display:info.userid || info.UserId || member} : null;
}

export async function verifyProvider(env, body) {
  const {provider,accessToken} = body;
  const issuer = provider === 'oidc' || (provider === 'feishu' && body.issuer && (body.issuer === 'https://open.larksuite.com' || body.issuer === env.FEISHU_ORIGIN))
    ? body.issuer : issuers[provider];
  if (!issuer || typeof issuer !== 'string' || (body.issuer && body.issuer !== issuer)) return null;
  if (provider === 'wecom') {
    const user = await wecom(env, body, issuer);
    return user && {provider,issuer,...user};
  }
  if (typeof accessToken !== 'string' || !accessToken || accessToken.length > 16384) return null;
  let subject, display;
  switch (provider) {
    case 'github': {
      const u = await userInfo('https://api.github.com/user',accessToken);
      if (!Number.isSafeInteger(u.id) || u.id <= 0) return null;
      subject = String(u.id);
      display = u.login;
      break;
    }
    case 'google':
    case 'oidc': {
      const uri = provider === 'google' ? 'https://openidconnect.googleapis.com/v1/userinfo'
        : configured(env.OIDC_USERINFO,issuer);
      if (!uri || new URL(uri).protocol !== 'https:') return null;
      const u = await userInfo(uri,accessToken);
      subject = u.sub;
      display = u.email || u.name;
      break;
    }
    case 'feishu': {
      const u = await userInfo(issuer + '/open-apis/authen/v1/user_info',accessToken);
      if (u.code !== 0) return null;
      subject = u.data.union_id || u.data.open_id;
      display = u.data.name || u.data.en_name;
      break;
    }
    default: return null;
  }
  if (typeof subject !== 'string' || !subject.trim()) return null;
  return {provider,issuer,subject:subject.trim(),display:display || subject};
}
