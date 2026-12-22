const usernamePattern=/^[a-z0-9][a-z0-9_.-]{2,31}$/;
export function registrationFields(input:{username:string;password:string;confirm:string;invite:string},publicRegistration=false){
  const username=input.username.trim(),invite_code=input.invite.trim();
  const bytes=new TextEncoder().encode(input.password).length;
  if(!usernamePattern.test(username)||bytes<12||bytes>72||input.confirm!==input.password)return null;
  if(input.invite===''&&publicRegistration)return {username,password:input.password};
  if(!invite_code||input.invite.length>128||/[\u0000-\u001f\u007f]/u.test(input.invite))return null;
  return {username,password:input.password,invite_code};
}
