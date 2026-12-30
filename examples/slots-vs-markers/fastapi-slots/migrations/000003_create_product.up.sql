CREATE TABLE IF NOT EXISTS "product" (
    "id" BIGSERIAL PRIMARY KEY,
    "category_id" BIGINT NOT NULL,
    "name" VARCHAR(255) NOT NULL,
    "price" NUMERIC(12, 2) NOT NULL,
    "stock" INTEGER NOT NULL,
    CONSTRAINT "fk_product_category_id" FOREIGN KEY ("category_id") REFERENCES "category" ("id"),
    CONSTRAINT "ck_product_price" CHECK ("price" >= 0),
    CONSTRAINT "ck_product_stock" CHECK ("stock" >= 0)
);
CREATE INDEX IF NOT EXISTS "idx_product_category_id" ON "product" ("category_id");

