-- SPDX-License-Identifier: Apache-2.0
-- The pinned OSS image has no management bootstrap flag. Replace these
-- default-tenant inserts when its CLI can provision a management client.
BEGIN;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
INSERT INTO applications (tenant_id,id,name,type,secret,oidc_client_metadata,custom_client_metadata)
SELECT 'default', 'qa'||app, app, 'SPA', encode(gen_random_bytes(16),'hex'),
  jsonb_build_object('redirectUris',array[origin||'/callback'],'postLogoutRedirectUris',array[origin,origin||'/']),
  jsonb_build_object('corsAllowedOrigins',array[origin])
FROM (VALUES ('accountsweb', :'accounts'),('console', :'console')) AS apps(app,origin);

INSERT INTO applications (tenant_id,id,name,type,secret,oidc_client_metadata)
SELECT 'default', client.id, service, 'MachineToMachine', client.secret,
  '{"redirectUris":[],"postLogoutRedirectUris":[]}'
FROM jsonb_each(:'machines'::jsonb) AS m(service,config),
  LATERAL jsonb_to_record(config) AS client(id text,secret text);
INSERT INTO application_secrets (tenant_id, application_id, name, value)
SELECT tenant_id,id,'qa',secret FROM applications WHERE tenant_id='default' AND type='MachineToMachine';
INSERT INTO applications_roles (tenant_id,id,application_id,role_id)
SELECT 'default','manager','qaaccounts',id FROM roles
WHERE tenant_id='default' AND name='Logto Management API access';

INSERT INTO resources (tenant_id,id,name,indicator)
SELECT 'default',name,name,'https://'||name||'.api.delino.io'
FROM jsonb_object_keys(:'machines'::jsonb) AS services(name);
INSERT INTO roles (tenant_id,id,name,description,type)
SELECT 'default',name,name,'Local QA','MachineToMachine'
FROM jsonb_object_keys(:'machines'::jsonb) AS services(name) WHERE name!='accounts';
INSERT INTO applications_roles (tenant_id,id,application_id,role_id)
SELECT 'default',id,'qa'||id,id FROM roles WHERE tenant_id='default' AND description='Local QA';
INSERT INTO roles (tenant_id,id,name,description,type) VALUES ('default','person','person','QA user','User');
INSERT INTO scopes (tenant_id,id,resource_id,name)
SELECT 'default',id,split_part(name,':',1),name FROM (VALUES
 ('org','accounts:organizations'),('billing','accounts:billing'),('access','accounts:product-access'),
 ('usage','accounts:report-usage'),('sandbox','ownsand:run-sandboxes'),('delegate','sandrun:act-for-user'),
 ('ownsand','ownsand:use'),('sandrun','sandrun:use'),('sandcrew','sandcrew:use'),
 ('sandflow','sandflow:use'),('gateway','gateway:manage')) AS permissions(id,name);
INSERT INTO roles_scopes (tenant_id,id,role_id,scope_id)
SELECT 'default',role||scope,role,scope FROM (VALUES
 ('person','org'),('person','billing'),('person','ownsand'),('person','sandrun'),
 ('person','sandcrew'),('person','sandflow'),('person','gateway'),
 ('ownsand','access'),('sandrun','access'),('sandcrew','access'),('sandflow','access'),('gateway','access'),
 ('ownsand','usage'),('sandrun','usage'),('sandflow','usage'),('gateway','usage'),
 ('sandrun','sandbox'),('sandcrew','delegate'),('sandflow','delegate')
) AS grants(role,scope);

INSERT INTO users (tenant_id,id,username,name,primary_email,password_encryption_method,password_encrypted)
SELECT 'default',username,username,username,username||'@example.test','Bcrypt',crypt(:'password',gen_salt('bf',10))
FROM (VALUES ('alice'),('bob')) AS people(username);
INSERT INTO users_roles (tenant_id,id,user_id,role_id)
VALUES ('default','alice','alice','person'), ('default','bob','bob','person');
COMMIT;
