-- What a code depends on, said by whoever adds the point.
--
-- One shop often charges under a different code for each payment system of the
-- card. Without the system, two correct records of one shop look like a
-- contradiction. The comment holds the rest that decides the code and has no
-- column of its own.
--
-- Both are optional: null means nobody said, never «any card».

-- +goose Up
alter table point_of_sale
    add column payment_system payment_system,
    add column comment        text check (char_length(comment) between 1 and 200);

comment on column point_of_sale.payment_system is
    'the payment system of the card this code was seen with; null = not stated';
comment on column point_of_sale.comment is
    'free text from whoever added the point, public once the point is approved';

-- +goose Down
alter table point_of_sale
    drop column comment,
    drop column payment_system;
